package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tts"
)

// countingSpeaker is a tts.Speaker that counts Close calls. It backs the
// lifecycle tests, which must prove that a controller closed the TTS engine it
// built WITHOUT loading the real engine (hundreds of megabytes).
type countingSpeaker struct {
	mu     sync.Mutex
	closes int
	closed chan struct{}
	once   sync.Once
}

func newCountingSpeaker() *countingSpeaker {
	return &countingSpeaker{closed: make(chan struct{})}
}

func (s *countingSpeaker) Speak(context.Context, string) error { return nil }
func (s *countingSpeaker) SetSpeed(float32)                    {}
func (s *countingSpeaker) Wait() error                         { return nil }

func (s *countingSpeaker) Close() error {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
	s.once.Do(func() { close(s.closed) })
	return nil
}

func (s *countingSpeaker) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

// speakerFactory records every speaker the controller asks for, so a test can
// tell a released speaker from a leaked one when more than one is built.
type speakerFactory struct {
	mu      sync.Mutex
	created []*countingSpeaker
}

// install replaces the package-level speaker constructor for one test.
func (f *speakerFactory) install(t *testing.T) {
	t.Helper()
	original := newTTSSpeaker
	newTTSSpeaker = func(config.TTSConfig) (tts.Speaker, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		s := newCountingSpeaker()
		f.created = append(f.created, s)
		return s, nil
	}
	t.Cleanup(func() { newTTSSpeaker = original })
}

func (f *speakerFactory) speakers() []*countingSpeaker {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*countingSpeaker(nil), f.created...)
}

func (f *speakerFactory) only(t *testing.T) *countingSpeaker {
	t.Helper()
	created := f.speakers()
	require.Len(t, created, 1, "expected exactly one speaker to be built")
	return created[0]
}

// azureProviderWithoutBaseURL is a config that loads and validates but whose
// provider cannot be constructed: the Azure engine requires base_url. It gives
// the lifecycle tests a REAL failure after the TTS speaker already exists.
const azureProviderWithoutBaseURL = `
[agents.default]
provider = "az"
model = "test-model"

[providers.az]
engine = "azure"
`

// writeConfig writes content into a fresh config.toml and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0600))
	return configPath
}

// TestNewControllerClosesSpeakerOnProviderBuildError guards the leak that
// motivated ding-c79b784d: NewController built the TTS speaker, then failed
// while building the provider, and returned (nil, err) — so the caller had no
// way to close the engine it had just loaded.
func TestNewControllerClosesSpeakerOnProviderBuildError(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	factory := &speakerFactory{}
	factory.install(t)

	ctrl, err := NewController(writeConfig(t, azureProviderWithoutBaseURL), "mobile", "", WithTTS(true))
	require.Error(t, err, "the azure provider cannot be built without base_url")
	require.Nil(t, ctrl, "a failed build must not return a controller")

	speaker := factory.only(t)
	require.Equal(t, 1, speaker.closeCount(), "the constructed speaker must be closed on a failed build")
}

// TestNewControllerClosesSpeakerOnSessionManagerError covers the other error
// return that sits between the speaker and the provider: the session manager.
func TestNewControllerClosesSpeakerOnSessionManagerError(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	factory := &speakerFactory{}
	factory.install(t)

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)
	// Sessions live next to the config file; a regular file at that path makes
	// chat.NewManager fail when it tries to create the directory.
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(configPath), "sessions"), []byte("not a dir"), 0600))

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(true))
	require.Error(t, err)
	require.Nil(t, ctrl)

	speaker := factory.only(t)
	require.Equal(t, 1, speaker.closeCount(), "the constructed speaker must be closed when the session manager fails")
}

// TestReloadConfigClosesFreshSpeakerOnFailedReload asserts both halves of the
// reload contract: the newly built speaker is released when the reload fails,
// and the speaker that is still in use is left alone.
func TestReloadConfigClosesFreshSpeakerOnFailedReload(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	factory := &speakerFactory{}
	factory.install(t)

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(true))
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	installed := factory.only(t)
	require.Zero(t, installed.closeCount())

	// A config that loads but whose provider cannot be constructed.
	require.NoError(t, os.WriteFile(configPath, []byte(azureProviderWithoutBaseURL), 0600))
	require.Error(t, ctrl.ReloadConfig(), "reload must fail when the new provider cannot be built")

	created := factory.speakers()
	require.Len(t, created, 2, "the failed reload must still have built its replacement speaker")
	require.Equal(t, 1, created[1].closeCount(), "the unused replacement speaker must be closed")
	require.Zero(t, created[0].closeCount(), "the working speaker must survive a failed reload")

	ctrl.mu.Lock()
	current := ctrl.speaker
	ctrl.mu.Unlock()
	require.Same(t, created[0], current, "the working speaker must still be installed")
}

// TestControllerCloseClosesSpeakerOnce covers the double-close half of the
// shutdown audit: Close is idempotent and releases the engine exactly once.
func TestControllerCloseClosesSpeakerOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	factory := &speakerFactory{}
	factory.install(t)

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "", WithTTS(true))
	require.NoError(t, err)

	speaker := factory.only(t)
	require.NoError(t, ctrl.Close())
	require.NoError(t, ctrl.Close(), "a second Close must be a no-op, not a double close")
	require.Equal(t, 1, speaker.closeCount())
}

// blockingProvider lists models only after the test releases it, so the test can
// observe controller state while the listing is in flight.
type blockingProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	models  []provider.ModelInfo
}

func newBlockingProvider(models ...provider.ModelInfo) *blockingProvider {
	return &blockingProvider{
		started: make(chan struct{}),
		release: make(chan struct{}),
		models:  models,
	}
}

func (p *blockingProvider) Name() string { return "blocking" }

func (p *blockingProvider) Complete(context.Context, provider.CompletionRequest) (provider.CompletionResponse, error) {
	return provider.CompletionResponse{}, nil
}

func (p *blockingProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-p.release:
		return p.models, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestSetModelDoesNotHoldLockDuringModelListing guards the "network under lock"
// half of ding-c79b784d: SetModel used to call ListModels while holding c.mu, so
// every other caller of the controller — /api/config, a status poll, another
// request on the same session — blocked for the length of a provider round trip.
func TestSetModelDoesNotHoldLockDuringModelListing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)
	defer func() { _ = ctrl.Close() }()

	prov := newBlockingProvider(provider.ModelInfo{ID: "blocking-model"})
	ctrl.SetProvider(prov)

	done := make(chan error, 1)
	go func() { done <- ctrl.SetModel("blocking-model") }()

	select {
	case <-prov.started:
	case <-time.After(10 * time.Second):
		t.Fatal("SetModel never reached the provider")
	}

	// While the provider call is parked, controller state must stay readable.
	readable := make(chan string, 1)
	go func() { readable <- ctrl.CurrentModelName() }()
	select {
	case <-readable:
	case <-time.After(5 * time.Second):
		close(prov.release)
		t.Fatal("SetModel held c.mu while listing provider models")
	}

	close(prov.release)
	require.NoError(t, <-done)
	require.Equal(t, "blocking-model", ctrl.CurrentModelName())
}
