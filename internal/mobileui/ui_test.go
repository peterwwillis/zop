//go:build fyne

package mobileui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/tts"
	"github.com/peterwwillis/zop/internal/whisper"
)

func TestScreenshot(t *testing.T) {
	app := test.NewApp()
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	if err != nil {
		t.Fatalf("ensure config file: %v", err)
	}

	controller, err := zopapp.NewController(configPath, "mobile", "")
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}

	window := NewWindow(app, controller)
	canvas, ok := window.Canvas().(interface{ Capture() image.Image })
	if !ok {
		t.Fatal("canvas does not support capture")
	}

	window.Canvas().Refresh(window.Content())
	imageFile := os.Getenv("ZOP_SCREENSHOT_PATH")
	if imageFile == "" {
		imageFile = filepath.Join(os.TempDir(), "zop-mobile-ui.png")
	}
	if err := os.MkdirAll(filepath.Dir(imageFile), 0755); err != nil {
		t.Fatalf("create screenshot directory: %v", err)
	}
	file, err := os.Create(imageFile)
	if err != nil {
		t.Fatalf("create screenshot: %v", err)
	}
	defer file.Close()

	if err := png.Encode(file, canvas.Capture()); err != nil {
		t.Fatalf("encode screenshot: %v", err)
	}

	t.Logf("wrote screenshot to %s", imageFile)
}

// TestSessionsDialogCloseClosesDialogWindowOnly guards the bug where the
// sessions dialog "Close" button closed the main application window.
func TestSessionsDialogCloseClosesDialogWindowOnly(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	writeSessionFile(t, controller, "alpha")
	window := NewWindow(app, controller)

	showSessionsDialog(window, controller, newTestBuffer(), func() {})

	sessionsWindow := findWindow(t, app, "Sessions")
	if sessionsWindow == window {
		t.Fatal("sessions dialog reused the main window")
	}

	test.Tap(findButton(t, sessionsWindow.Content(), "Close"))

	if hasWindow(app, sessionsWindow) {
		t.Fatal("Close did not close the sessions dialog window")
	}
	if !hasWindow(app, window) {
		t.Fatal("Close on the sessions dialog closed the main application window")
	}
}

func TestRecordDoubleTapOpensOnePermissionPrompt(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	recordButton := findButton(t, window.Content(), "Record")

	prompts := stubMicrophonePermission(t)
	captures := stubRecordAndTranscribe(t, "hello")

	test.Tap(recordButton)
	test.Tap(recordButton)

	if got := len(prompts.answers); got != 1 {
		t.Fatalf("expected 1 permission prompt, got %d", got)
	}
	if got := captures.Load(); got != 0 {
		t.Fatalf("no capture should start before permission, got %d", got)
	}
}

func TestRecordRepeatConfirmationStartsOneCapture(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	recordButton := findButton(t, window.Content(), "Record")

	prompts := stubMicrophonePermission(t)
	captures := stubRecordAndTranscribe(t, "hello")

	test.Tap(recordButton)
	answer := prompts.answers[0]
	// A repeated confirmation (stale dialog callback) must not start a second
	// capture.
	answer(true)
	answer(true)

	waitFor(t, "capture to finish", func() bool {
		return captures.Load() == 1 && recordButton.Text == "Record"
	})
	time.Sleep(20 * time.Millisecond)
	if got := captures.Load(); got != 1 {
		t.Fatalf("expected 1 capture, got %d", got)
	}
	if got := len(prompts.answers); got != 1 {
		t.Fatalf("expected 1 permission prompt, got %d", got)
	}
}

func TestRecordDeniedPermissionResetsGuard(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	recordButton := findButton(t, window.Content(), "Record")

	prompts := stubMicrophonePermission(t)
	captures := stubRecordAndTranscribe(t, "hello")

	test.Tap(recordButton)
	prompts.answers[0](false)

	test.Tap(recordButton)
	if got := len(prompts.answers); got != 2 {
		t.Fatalf("expected a new prompt after denial, got %d prompts", got)
	}
	prompts.answers[1](true)

	waitFor(t, "capture to finish", func() bool {
		return captures.Load() == 1 && recordButton.Text == "Record"
	})
}

func TestRecordTapWhileCapturingStartsNoSecondCapture(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	recordButton := findButton(t, window.Content(), "Record")

	prompts := stubMicrophonePermission(t)
	release := make(chan struct{})
	captures := stubBlockingRecordAndTranscribe(t, release)

	test.Tap(recordButton)
	prompts.answers[0](true)

	test.Tap(recordButton)
	if got := len(prompts.answers); got != 1 {
		t.Fatalf("tap during capture must not open a prompt, got %d prompts", got)
	}
	if got := captures.Load(); got != 1 {
		t.Fatalf("expected 1 capture, got %d", got)
	}

	close(release)
	waitFor(t, "capture to finish", func() bool { return recordButton.Text == "Record" })
}

func TestRecordGuard(t *testing.T) {
	var guard recordGuard

	if !guard.requestPermission() {
		t.Fatal("first tap must claim the prompt slot")
	}
	if guard.requestPermission() {
		t.Fatal("second tap must not claim the prompt slot twice")
	}
	if guard.isCapturing() {
		t.Fatal("capture must not run before permission is granted")
	}
	if !guard.grantPermission() {
		t.Fatal("granting permission must start the capture")
	}
	if guard.grantPermission() {
		t.Fatal("a repeated grant must not start a second capture")
	}
	if !guard.isCapturing() {
		t.Fatal("capture must be reported as running")
	}
	if guard.requestPermission() {
		t.Fatal("no prompt may be claimed while capturing")
	}

	guard.finishCapture()
	if guard.isCapturing() {
		t.Fatal("capture must be reported as finished")
	}
	if !guard.requestPermission() {
		t.Fatal("the guard must accept a new prompt after the capture finished")
	}

	guard.cancelPermission()
	if !guard.requestPermission() {
		t.Fatal("the guard must accept a new prompt after a cancel")
	}
}

// TestTTSToggleReloadsConfigOffUIThread guards the bug where enabling TTS (and
// the first TTS model download) ran on the UI thread and froze the app.
func TestTTSToggleReloadsConfigOffUIThread(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	toggle := findCheck(t, window.Content(), "TTS")
	statusLabel := findLabel(t, window.Content(), statusIdle)

	release := make(chan struct{})
	reloads := stubBlockingReloadConfig(t, release)

	test.Tap(toggle)

	waitFor(t, "reload to start", func() bool { return reloads.Load() == 1 })
	if !toggle.Disabled() {
		t.Fatal("TTS toggle must be disabled while the config reloads")
	}
	if statusLabel.Text != statusReloadingConfig {
		t.Fatalf("status should show progress, got %q", statusLabel.Text)
	}

	close(release)
	waitFor(t, "reload to finish", func() bool { return !toggle.Disabled() })
	if statusLabel.Text != statusIdle {
		t.Fatalf("status should return to %q, got %q", statusIdle, statusLabel.Text)
	}
}

// TestTTSToggleOffDisablesTTS guards the bug where turning the TTS toggle off
// did nothing: only the on path acted (an async config reload), so the speaker
// stayed loaded and the TTS model was never released.
func TestTTSToggleOffDisablesTTS(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	toggle := findCheck(t, window.Content(), "TTS")

	reloads := stubInstantReloadConfig(t)
	disables := stubDisableControllerTTS(t)

	// Turning TTS on reloads the config asynchronously and must not disable.
	test.Tap(toggle)
	waitFor(t, "reload to finish", func() bool { return reloads.Load() == 1 && !toggle.Disabled() })
	if got := disables.count.Load(); got != 0 {
		t.Fatalf("turning TTS on must not disable the speaker, got %d calls", got)
	}

	// Turning it off releases the speaker.
	test.Tap(toggle)
	if got := disables.count.Load(); got != 1 {
		t.Fatalf("turning TTS off must disable the speaker once, got %d calls", got)
	}
	if got := reloads.Load(); got != 1 {
		t.Fatalf("turning TTS off must not reload the config, got %d reloads", got)
	}
	if disables.controller != controller {
		t.Fatal("the speaker must be disabled on the window's controller")
	}
}

// TestTTSToggleOnAfterOffReloadsConfig checks the two halves stay wired to the
// same controller: turning TTS back on still goes through the asynchronous
// reload, which is what builds a speaker again after it was released.
func TestTTSToggleOnAfterOffReloadsConfig(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	toggle := findCheck(t, window.Content(), "TTS")
	disables := stubDisableControllerTTS(t)

	releaseOn := make(chan struct{})
	onReloads := stubBlockingReloadConfig(t, releaseOn)
	test.Tap(toggle)
	waitFor(t, "first reload to start", func() bool { return onReloads.Load() == 1 })
	close(releaseOn)
	waitFor(t, "first reload to finish", func() bool { return !toggle.Disabled() })

	test.Tap(toggle) // off
	waitFor(t, "speaker to be disabled", func() bool { return disables.count.Load() == 1 })

	// Turning it back on reloads the config asynchronously again: the toggle is
	// disabled for the duration, so the reload is off the UI thread.
	releaseAgain := make(chan struct{})
	onAgain := stubBlockingReloadConfig(t, releaseAgain)
	test.Tap(toggle)
	waitFor(t, "second reload to start", func() bool { return onAgain.Load() == 1 })
	if !toggle.Disabled() {
		t.Fatal("the TTS toggle must be disabled while the config reloads")
	}
	close(releaseAgain)
	waitFor(t, "second reload to finish", func() bool { return !toggle.Disabled() })
}

// TestSendPromptShowsToolRoundStatus guards the regression where mobile still
// called the three-argument SendPrompt: tool rounds were reported out of band
// and mobile ignored them, so the status label never showed that a tool round
// was running. The notice must reach the status label and must never become
// transcript text.
func TestSendPromptShowsToolRoundStatus(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	promptEntry := findEntry(t, window.Content(), promptPlaceholder)
	transcript := findTranscriptEntry(t, window.Content())
	statusLabel := findLabel(t, window.Content(), statusIdle)

	afterStatus := make(chan struct{})
	afterStream := make(chan struct{})
	stubSendPromptWithStatus(t, func(stream, status func(string)) (string, error) {
		if status != nil {
			status("tool round")
		}
		<-afterStatus
		if stream != nil {
			stream("partial answer")
		}
		<-afterStream
		return "final answer", nil
	})

	promptEntry.OnSubmitted("hi")

	waitFor(t, "tool round status", func() bool { return statusLabel.Text == statusToolRound })
	if got := transcript.Text; strings.Contains(got, statusToolRound) || strings.Contains(got, "tool round") {
		t.Fatalf("a tool-round notice must not become transcript text, got %q", got)
	}

	// Reply text arriving after the round drops the progress text again.
	close(afterStatus)
	waitFor(t, "transcript text", func() bool { return strings.Contains(transcript.Text, "partial answer") })
	waitFor(t, "status back to processing", func() bool { return statusLabel.Text == statusProcessing })

	close(afterStream)
	waitFor(t, "turn to finish", func() bool { return statusLabel.Text == statusIdle })
	if got := transcript.Text; strings.Contains(got, "tool round") || strings.Contains(got, statusToolRound) {
		t.Fatalf("a tool-round notice must not become transcript text, got %q", got)
	}
}

// TestTranscriptHidesSystemAndToolRoles guards the regression that arrived with
// the system-prompt handling in the controller: the in-memory transcript always
// carries a fresh system prefix (agent prompt, ZOP.md, tools notice) plus
// tool-role traffic. The web API filters those out; the mobile transcript used
// to render them, putting the user's private instructions on the phone screen.
func TestTranscriptHidesSystemAndToolRoles(t *testing.T) {
	app := test.NewApp()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if _, err := config.EnsureConfigFile(configPath); err != nil {
		t.Fatalf("ensure config file: %v", err)
	}
	// The agent needs a system prompt BEFORE the controller is built, so the
	// live transcript really carries a system prefix.
	if err := config.UpdateRaw(configPath, func(raw config.RawConfig) error {
		agents := raw.EnsureSection("agents")
		acfg, ok := agents["default"].(map[string]interface{})
		if !ok {
			acfg = make(map[string]interface{})
		}
		acfg["system_prompt"] = "PRIVATE INSTRUCTIONS"
		agents["default"] = acfg
		return nil
	}); err != nil {
		t.Fatalf("set agent system prompt: %v", err)
	}

	controller, err := zopapp.NewController(configPath, "mobile", "")
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer func() { _ = controller.Close() }()

	// A legacy session file that still holds system and tool messages. The
	// file name carries the agent suffix the controller looks up, exactly like
	// sessionNameLocked does.
	sessionDir := filepath.Join(filepath.Dir(configPath), "sessions")
	if err := os.MkdirAll(sessionDir, 0700); err != nil {
		t.Fatalf("create session dir: %v", err)
	}
	legacy := `{"role":"system","content":"PRIVATE INSTRUCTIONS"}` + "\n" +
		`{"role":"user","content":"hello"}` + "\n" +
		`{"role":"assistant","content":"hi"}` + "\n" +
		`{"role":"tool","content":"tool output","tool_id":"call_1"}` + "\n"
	sessionFile := filepath.Join(sessionDir, "stored-"+controller.ActiveAgent()+".json")
	if err := os.WriteFile(sessionFile, []byte(legacy), 0600); err != nil {
		t.Fatalf("write session file: %v", err)
	}
	if err := controller.SwitchSession("stored"); err != nil {
		t.Fatalf("switch session: %v", err)
	}

	// Test setup: the live transcript really carries both role kinds.
	var sawSystem, sawTool bool
	for _, msg := range controller.Messages() {
		switch msg.Role {
		case "system":
			sawSystem = true
		case "tool":
			sawTool = true
		}
	}
	if !sawSystem || !sawTool {
		t.Fatalf("test setup: transcript missing roles (system=%v tool=%v)", sawSystem, sawTool)
	}

	window := NewWindow(app, controller)
	text := findTranscriptEntry(t, window.Content()).Text

	if strings.Contains(text, "PRIVATE INSTRUCTIONS") || strings.Contains(text, "System:") {
		t.Fatalf("the system prompt must not be rendered in the transcript, got %q", text)
	}
	if strings.Contains(text, "tool output") {
		t.Fatalf("tool traffic must not be rendered in the transcript, got %q", text)
	}
	if !strings.Contains(text, "You: hello") || !strings.Contains(text, "Assistant: hi") {
		t.Fatalf("conversation turns must still render, got %q", text)
	}
}

// TestSendSeamUsesStatusAwarePrompt checks the wiring the stubbed UI test cannot
// see: the send seam itself must call the status-aware controller method. Calling
// the three-argument SendPrompt there would silently drop every tool-round
// notice again, which is exactly the regression this ticket fixes.
func TestSendSeamUsesStatusAwarePrompt(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "ui.go", nil, 0)
	if err != nil {
		t.Fatalf("parse ui.go: %v", err)
	}

	var seam ast.Node
	ast.Inspect(file, func(node ast.Node) bool {
		if seam != nil {
			return false
		}
		var lhs []*ast.Ident
		var rhs []ast.Expr
		switch decl := node.(type) {
		case *ast.ValueSpec: // var sendPromptWithStatus = func(...) ...
			lhs, rhs = decl.Names, decl.Values
		case *ast.AssignStmt:
			for _, expr := range decl.Lhs {
				if ident, ok := expr.(*ast.Ident); ok {
					lhs = append(lhs, ident)
				}
			}
			rhs = decl.Rhs
		default:
			return true
		}
		if len(lhs) != 1 || len(rhs) != 1 || lhs[0].Name != "sendPromptWithStatus" {
			return true
		}
		seam = rhs[0]
		return false
	})
	if seam == nil {
		t.Fatal("sendPromptWithStatus seam not found in ui.go")
	}

	var usesStatusAware, usesPlain bool
	ast.Inspect(seam, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "SendPromptWithStatus":
			usesStatusAware = true
		case "SendPrompt":
			usesPlain = true
		}
		return true
	})

	if usesPlain || !usesStatusAware {
		t.Fatal("the mobile send seam must call controller.SendPromptWithStatus, not SendPrompt: the three-argument wrapper drops tool-round notices")
	}
}

// TestConfigSaveReloadsConfigOffUIThread covers the second synchronous reload
// call site: the config window Save button.
func TestConfigSaveReloadsConfigOffUIThread(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	showConfigWindow(app, window, controller, newTestBuffer(), func() {})

	cfgWindow := findWindow(t, app, "Configuration")
	saveButton := findButton(t, cfgWindow.Content(), "Save")

	release := make(chan struct{})
	reloads := stubBlockingReloadConfig(t, release)

	test.Tap(saveButton)

	waitFor(t, "reload to start", func() bool { return reloads.Load() == 1 })
	if !saveButton.Disabled() {
		t.Fatal("Save must be disabled while the config reloads")
	}
	if !hasLabelText(cfgWindow.Content(), statusReloadingConfig) {
		t.Fatal("config window should show reload progress")
	}

	close(release)
	waitFor(t, "reload to finish", func() bool { return !saveButton.Disabled() })
	if hasLabelText(cfgWindow.Content(), statusReloadingConfig) {
		t.Fatal("config window should clear the reload progress text")
	}
}

// TestRecordShowsTranscribingStatus guards the record flow showing no progress:
// while the capture runs, the status label must reflect that recording stopped
// and transcription started.
func TestRecordShowsTranscribingStatus(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	window := NewWindow(app, controller)
	recordButton := findButton(t, window.Content(), "Record")
	statusLabel := findLabel(t, window.Content(), statusIdle)

	prompts := stubMicrophonePermission(t)
	release := make(chan struct{})
	captures := stubProgressRecordAndTranscribe(t, release)

	test.Tap(recordButton)
	prompts.answers[0](true)

	waitFor(t, "transcribing status", func() bool {
		return captures.Load() == 1 && statusLabel.Text == statusTranscribing
	})

	close(release)
	waitFor(t, "capture to finish", func() bool {
		return recordButton.Text == "Record" && statusLabel.Text == statusIdle
	})
}

// TestMobileControllerEnablesTTS guards the bug where cmd/zop-mobile built the
// controller without enabling TTS: ttsEnabled stayed false, no speaker was ever
// created and the TTS toggle could not speak on Android.
//
// TTS enablement is observed through ReloadConfig, which reports a speaker
// initialization failure as an error only when TTS was enabled at construction.
// Without a speaker model the failure is swallowed as "TTS is optional".
func TestMobileControllerEnablesTTS(t *testing.T) {
	if !tts.IsBuiltIn() {
		t.Skip("TTS support is not compiled in: the stub speaker swallows all failures, so the enabled flag is not observable")
	}

	// Make speaker setup fail fast without a network download: a model path
	// below a regular file cannot be created.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	t.Setenv("ZOP_TTS_MODEL", filepath.Join(blocker, "tts"))

	configPath := filepath.Join(t.TempDir(), "config.toml")
	if _, err := config.EnsureConfigFile(configPath); err != nil {
		t.Fatalf("ensure config file: %v", err)
	}

	controller, err := NewController(configPath)
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer func() { _ = controller.Close() }()

	err = controller.ReloadConfig()
	if err == nil || !strings.Contains(err.Error(), "TTS") {
		t.Fatalf("controller built for the mobile UI must have TTS enabled, so the speaker failure must be reported; got %v", err)
	}
}

// TestMobileMainUsesTTSEnabledConstructor checks the wiring that cannot be
// observed from this package: cmd/zop-mobile/main.go must build its controller
// through mobileui.NewController. A direct zopapp.NewController call there would
// leave TTS disabled again and silently break the TTS toggle on Android.
func TestMobileMainUsesTTSEnabledConstructor(t *testing.T) {
	mainPath := filepath.Join("..", "..", "cmd", "zop-mobile", "main.go")
	file, err := parser.ParseFile(token.NewFileSet(), mainPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", mainPath, err)
	}

	var usesMobileConstructor, usesDirectConstructor bool
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch {
		case pkg.Name == "mobileui" && sel.Sel.Name == "NewController":
			usesMobileConstructor = true
		case pkg.Name == "zopapp" && sel.Sel.Name == "NewController":
			usesDirectConstructor = true
		}
		return true
	})

	if usesDirectConstructor {
		t.Fatal("cmd/zop-mobile/main.go must not build the controller with zopapp.NewController: that leaves TTS disabled")
	}
	if !usesMobileConstructor {
		t.Fatal("cmd/zop-mobile/main.go must build the controller with mobileui.NewController")
	}
}

// TestSessionsSwitchDialogAttachesToSessionsWindow guards the dialog z-order
// bug: while the sessions window is up, its Switch result dialog must attach to
// the sessions window, not the main window, which is behind it. Fyne shows a
// dialog as an overlay on its parent window's canvas, which is what is observed
// here; the stacking order itself is platform behaviour a test driver cannot
// simulate.
func TestSessionsSwitchDialogAttachesToSessionsWindow(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	writeSessionFile(t, controller, "alpha")
	window := NewWindow(app, controller)
	// The main window is shown in the app, so it has a canvas a dialog can
	// wrongly attach itself to.
	window.Show()

	sessions := showSessionsDialog(window, controller, newTestBuffer(), func() {})
	if sessions == nil {
		t.Fatal("sessions dialog was not created")
	}
	sessionsWindow := findWindow(t, app, "Sessions")
	if sessions.win != sessionsWindow {
		t.Fatal("sessions dialog does not own the sessions window")
	}

	sessions.selected = "alpha"
	test.Tap(findButton(t, sessionsWindow.Content(), "Switch"))

	assertDialogOnSessionsWindow(t, window, sessionsWindow)
}

// TestSessionsDeleteDialogAttachesToSessionsWindow covers the Delete
// confirmation dialog, which is the other dialog shown while the sessions
// window is up.
func TestSessionsDeleteDialogAttachesToSessionsWindow(t *testing.T) {
	app := test.NewApp()
	controller := newTestController(t)
	writeSessionFile(t, controller, "alpha")
	window := NewWindow(app, controller)
	// The main window is shown in the app, so it has a canvas a dialog can
	// wrongly attach itself to.
	window.Show()

	sessions := showSessionsDialog(window, controller, newTestBuffer(), func() {})
	if sessions == nil {
		t.Fatal("sessions dialog was not created")
	}
	sessionsWindow := findWindow(t, app, "Sessions")

	sessions.selected = "alpha"
	test.Tap(findButton(t, sessionsWindow.Content(), "Delete"))

	assertDialogOnSessionsWindow(t, window, sessionsWindow)
}

// assertDialogOnSessionsWindow checks that a dialog is showing on the sessions
// window and none is attached to the main window behind it.
func assertDialogOnSessionsWindow(t *testing.T, main, sessions fyne.Window) {
	t.Helper()
	if sessions.Canvas().Overlays().Top() == nil {
		t.Fatal("expected a dialog on the sessions window")
	}
	if main.Canvas().Overlays().Top() != nil {
		t.Fatal("dialog was attached to the main window, which is behind the sessions window")
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func newTestController(t *testing.T) *zopapp.Controller {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if _, err := config.EnsureConfigFile(configPath); err != nil {
		t.Fatalf("ensure config file: %v", err)
	}
	controller, err := zopapp.NewController(configPath, "mobile", "")
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	return controller
}

func newTestBuffer() *transcriptBuffer {
	entry := newDebounceMultiLineEntry()
	return newTranscriptBuffer(entry, container.NewVScroll(entry))
}

// writeSessionFile stores a session next to the config file so the sessions
// dialog has something to list.
func writeSessionFile(t *testing.T, controller *zopapp.Controller, name string) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(controller.ConfigPath()), "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("create session dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte("[]"), 0600); err != nil {
		t.Fatalf("write session file: %v", err)
	}
}

type permissionPrompts struct {
	answers []func(bool)
}

// stubMicrophonePermission replaces the permission prompt with a recorder of
// the answer callbacks so tests can answer them directly.
func stubMicrophonePermission(t *testing.T) *permissionPrompts {
	t.Helper()
	prompts := &permissionPrompts{}
	promptMicrophonePermission = func(_ fyne.Window, answer func(bool)) {
		prompts.answers = append(prompts.answers, answer)
	}
	t.Cleanup(func() { promptMicrophonePermission = showMicrophonePermissionDialog })
	return prompts
}

func stubRecordAndTranscribe(t *testing.T, text string) *atomic.Int32 {
	t.Helper()
	captures := &atomic.Int32{}
	recordAndTranscribe = func(func(string)) (string, error) {
		captures.Add(1)
		return text, nil
	}
	t.Cleanup(func() { recordAndTranscribe = whisper.RecordAndTranscribeWithProgress })
	return captures
}

func stubBlockingRecordAndTranscribe(t *testing.T, release <-chan struct{}) *atomic.Int32 {
	t.Helper()
	captures := &atomic.Int32{}
	recordAndTranscribe = func(func(string)) (string, error) {
		captures.Add(1)
		<-release
		return "blocked capture", nil
	}
	t.Cleanup(func() { recordAndTranscribe = whisper.RecordAndTranscribeWithProgress })
	return captures
}

// stubProgressRecordAndTranscribe reports capture progress and then blocks until
// release is closed, so a test can observe the UI during transcription.
func stubProgressRecordAndTranscribe(t *testing.T, release <-chan struct{}) *atomic.Int32 {
	t.Helper()
	captures := &atomic.Int32{}
	recordAndTranscribe = func(progress func(string)) (string, error) {
		captures.Add(1)
		if progress != nil {
			progress("recording stopped; Whisper transcription started")
		}
		<-release
		return "transcribed text", nil
	}
	t.Cleanup(func() { recordAndTranscribe = whisper.RecordAndTranscribeWithProgress })
	return captures
}

func stubBlockingReloadConfig(t *testing.T, release <-chan struct{}) *atomic.Int32 {
	t.Helper()
	reloads := &atomic.Int32{}
	reloadControllerConfig = func(*zopapp.Controller) error {
		reloads.Add(1)
		<-release
		return nil
	}
	t.Cleanup(func() {
		reloadControllerConfig = func(controller *zopapp.Controller) error {
			return controller.ReloadConfig()
		}
	})
	return reloads
}

// stubInstantReloadConfig replaces the config reload with one that succeeds at
// once, so a test can count reloads without holding the UI.
func stubInstantReloadConfig(t *testing.T) *atomic.Int32 {
	t.Helper()
	reloads := &atomic.Int32{}
	reloadControllerConfig = func(*zopapp.Controller) error {
		reloads.Add(1)
		return nil
	}
	t.Cleanup(func() {
		reloadControllerConfig = func(controller *zopapp.Controller) error {
			return controller.ReloadConfig()
		}
	})
	return reloads
}

// disableRecorder records the controller passed to the TTS disable seam.
type disableRecorder struct {
	count      *atomic.Int32
	controller *zopapp.Controller
}

// stubDisableControllerTTS replaces the speaker shutdown seam so a test can
// observe the TTS toggle-off path without a speech model.
func stubDisableControllerTTS(t *testing.T) *disableRecorder {
	t.Helper()
	recorder := &disableRecorder{count: &atomic.Int32{}}
	disableControllerTTS = func(controller *zopapp.Controller) {
		recorder.count.Add(1)
		recorder.controller = controller
	}
	t.Cleanup(func() {
		disableControllerTTS = func(controller *zopapp.Controller) {
			controller.DisableTTS()
		}
	})
	return recorder
}

// stubSendPromptWithStatus replaces the send seam. fn receives the stream and
// status callbacks the UI passed in, so a test can drive a turn without a
// provider.
func stubSendPromptWithStatus(t *testing.T, fn func(stream, status func(string)) (string, error)) {
	t.Helper()
	sendPromptWithStatus = func(_ *zopapp.Controller, _ context.Context, _ string, stream, status func(string)) (string, error) {
		return fn(stream, status)
	}
	t.Cleanup(func() {
		sendPromptWithStatus = func(controller *zopapp.Controller, ctx context.Context, prompt string, stream, status func(string)) (string, error) {
			return controller.SendPromptWithStatus(ctx, prompt, stream, status)
		}
	})
}

// findEntry returns the entry whose placeholder matches, so a test can submit a
// prompt through the real window.
func findEntry(t *testing.T, root fyne.CanvasObject, placeholder string) *debounceEntry {
	t.Helper()
	var found *debounceEntry
	walkObjects(root, func(obj fyne.CanvasObject) {
		if entry, ok := obj.(*debounceEntry); ok && found == nil && entry.PlaceHolder == placeholder {
			found = entry
		}
	})
	if found == nil {
		t.Fatalf("entry with placeholder %q not found", placeholder)
	}
	return found
}

// findTranscriptEntry returns the disabled multi-line entry that renders the
// conversation transcript.
func findTranscriptEntry(t *testing.T, root fyne.CanvasObject) *debounceEntry {
	t.Helper()
	var found *debounceEntry
	walkObjects(root, func(obj fyne.CanvasObject) {
		if entry, ok := obj.(*debounceEntry); ok && found == nil && entry.MultiLine && entry.Disabled() {
			found = entry
		}
	})
	if found == nil {
		t.Fatal("transcript entry not found")
	}
	return found
}

func walkObjects(root fyne.CanvasObject, visit func(fyne.CanvasObject)) {
	if root == nil {
		return
	}
	visit(root)
	switch obj := root.(type) {
	case *fyne.Container:
		for _, child := range obj.Objects {
			walkObjects(child, visit)
		}
	case *container.Scroll:
		walkObjects(obj.Content, visit)
	}
}

func findButton(t *testing.T, root fyne.CanvasObject, text string) *widget.Button {
	t.Helper()
	var found *widget.Button
	walkObjects(root, func(obj fyne.CanvasObject) {
		if button, ok := obj.(*widget.Button); ok && found == nil && button.Text == text {
			found = button
		}
	})
	if found == nil {
		t.Fatalf("button %q not found", text)
	}
	return found
}

func findCheck(t *testing.T, root fyne.CanvasObject, text string) *widget.Check {
	t.Helper()
	var found *widget.Check
	walkObjects(root, func(obj fyne.CanvasObject) {
		if check, ok := obj.(*widget.Check); ok && found == nil && check.Text == text {
			found = check
		}
	})
	if found == nil {
		t.Fatalf("check %q not found", text)
	}
	return found
}

func findLabel(t *testing.T, root fyne.CanvasObject, text string) *widget.Label {
	t.Helper()
	var found *widget.Label
	walkObjects(root, func(obj fyne.CanvasObject) {
		if label, ok := obj.(*widget.Label); ok && found == nil && label.Text == text {
			found = label
		}
	})
	if found == nil {
		t.Fatalf("label %q not found", text)
	}
	return found
}

func hasLabelText(root fyne.CanvasObject, text string) bool {
	found := false
	walkObjects(root, func(obj fyne.CanvasObject) {
		if label, ok := obj.(*widget.Label); ok && label.Text == text {
			found = true
		}
	})
	return found
}

func findWindow(t *testing.T, app fyne.App, title string) fyne.Window {
	t.Helper()
	for _, win := range app.Driver().AllWindows() {
		if win.Title() == title {
			return win
		}
	}
	t.Fatalf("window %q not found", title)
	return nil
}

func hasWindow(app fyne.App, target fyne.Window) bool {
	for _, win := range app.Driver().AllWindows() {
		if win == target {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
