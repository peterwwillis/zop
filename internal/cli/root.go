// Package cli implements the zop command-line interface.
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"text/template"
	"time"

	"github.com/peterh/liner"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	zopengine "github.com/peterwwillis/zop/internal/engine"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/peterwwillis/zop/internal/tts"
	"github.com/peterwwillis/zop/internal/whisper"
)

// Execute runs the root command with the provided arguments. The exit status
// tells a usage mistake (2) from a failed run (1).
func Execute(args []string) {
	root := newRootCmd()
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		os.Exit(exitCode(err))
	}
}

// globalFlags are shared across the root command and subcommands.
type globalFlags struct {
	configFile string
	agent      string
	verbose    bool
	debug      bool
	noTools    bool
}

var sessionPartSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func newRootCmd() *cobra.Command {
	gf := &globalFlags{}

	root := &cobra.Command{
		Use:   "zop [flags]",
		Short: "zop – an AI CLI tool",
		Long: `zop is a multi-provider AI assistant for the command line.

Supported providers: openai, anthropic, google, openrouter, ollama.

The prompt can be supplied as:
  - Prompt flag:  zop -p "hello"
  - Interactive mode:  zop -i "hello"  (or just zop -i for no initial prompt)
  - Standard input (pipe):  echo "hello" | zop
  - Microphone (whisper-enabled builds):  zop --voice`,
		Example: `  zop -p "What is the capital of France?"
  zop -i "Review this code"
  zop -i
  echo "Explain recursion" | zop
  zop --chat mysession --interactive`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCompletion(cmd, args, gf)
		},
		SilenceUsage: true,
		Args:         cobra.ArbitraryArgs,
	}

	// A rejected flag is a usage error (exit 2), not a runtime failure. Cobra
	// inherits this hook down the whole command tree.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return asUsageError(err)
	})

	// Global flags
	root.PersistentFlags().StringVarP(&gf.configFile, "config", "C", "", "config file (default: ~/.config/zop/config.toml)")
	root.PersistentFlags().StringVarP(&gf.agent, "agent", "a", "default", "agent to use (defined in config)")
	root.PersistentFlags().BoolVarP(&gf.verbose, "verbose", "v", false, "verbose output")
	root.PersistentFlags().BoolVarP(&gf.debug, "debug", "d", false, "enable debug diagnostics (sets ZOP_DEBUG_VAD=1)")
	root.PersistentFlags().BoolVarP(&gf.noTools, "no-tools", "T", false, "disable tool calling support")

	// Completion-specific flags (attached to root so they appear in help)
	root.Flags().StringP("chat", "c", "", "chat session name for multi-turn conversations")
	root.Flags().StringP("resume", "r", "", "resume a previous interactive session")
	root.Flags().StringP("prompt", "p", "", "prompt to send (default: read from stdin); use @template to use a prompt template, e.g. -p \"@sh list files\"")
	root.Flags().StringP("system", "S", "", "system prompt override")
	root.Flags().BoolP("interactive", "i", false, "interactive chat session (accepts initial prompt as argument)")
	root.Flags().Bool("no-stream", false, "disable streaming output")
	root.Flags().BoolP("voice", "V", false, "record prompt from microphone (requires whisper-enabled build)")
	root.Flags().Bool("voice-manual", false, "disable silence auto-stop in voice mode; press Ctrl-D when ready")
	root.Flags().BoolP("tts", "t", false, "output response to voice (requires tts-enabled build)")
	root.Flags().Float32("tts-speed", 0, "TTS speech speed (e.g. 1.2)")
	root.Flags().Int("tts-delay", 0, "TTS safety delay in milliseconds")
	root.Flags().String("tts-model", "", "TTS model name (e.g. vits-piper-en_US-amy-low)")
	root.Flags().String("wake-word", "", "word or phrase to wake up and listen")
	root.Flags().String("stop-word", "", "word or phrase to stop listening")

	// Subcommands
	root.AddCommand(newChatCmd(gf))
	root.AddCommand(newConfigCmd(gf))
	root.AddCommand(newWebCmd(gf))
	root.AddCommand(newVersionCmd())

	return root
}

// noPromptGiven reports whether the command line carries no prompt source at
// all and stdin is a terminal, i.e. the case where waiting for input can only
// block.
func noPromptGiven(cmd *cobra.Command) bool {
	if cmd.Flags().Changed("prompt") {
		return false
	}
	for _, name := range []string{"interactive", "voice"} {
		if on, err := cmd.Flags().GetBool(name); err == nil && on {
			return false
		}
	}
	return isTerminal(cmd.InOrStdin())
}

func normalizeText(s string) string {
	s = strings.ToLower(s)
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
		} else {
			sb.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

// applyTTSTimingOverrides applies --tts-speed/--tts-delay to the config only
// when the flags were explicitly changed. Using Changed() (not truthiness) is
// what lets an explicit `--tts-speed 0` reset the configured speed.
func applyTTSTimingOverrides(cfg *config.Config, flags *pflag.FlagSet, speed float32, delay int) {
	if flags.Changed("tts-delay") {
		cfg.TTS.SafetyDelayMS = delay
	}
	if flags.Changed("tts-speed") {
		cfg.TTS.Speed = speed
	}
}

func runCompletion(cmd *cobra.Command, args []string, gf *globalFlags) error {
	resumeSession, _ := cmd.Flags().GetString("resume")

	// Read resumed session metadata FIRST so its settings apply before the
	// config is loaded (meta.ConfigFile selects the config) and before any
	// flags are read into locals below (M9).
	if resumeSession != "" {
		sessionMgr, err := chat.NewManager("")
		if err != nil {
			return err
		}
		exists, err := sessionMgr.Exists(resumeSession)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("session %q does not exist", resumeSession)
		}
		meta, err := sessionMgr.GetMetadata(resumeSession)
		if err != nil {
			return err
		}
		if meta != nil {
			// setFlag records failures so ignored flag-set errors cannot silently
			// drop resumed-session settings.
			var flagErrs []error
			setFlag := func(name, value string) {
				if err := cmd.Flags().Set(name, value); err != nil {
					flagErrs = append(flagErrs, fmt.Errorf("setting --%s: %w", name, err))
				}
			}
			if meta.Verbose {
				gf.verbose = true
				setFlag("verbose", "true")
			}
			if meta.Debug {
				gf.debug = true
				setFlag("debug", "true")
			}
			if meta.NoTools {
				gf.noTools = true
				setFlag("no-tools", "true")
			}
			if meta.Agent != "" {
				gf.agent = meta.Agent
			}
			if meta.ConfigFile != "" {
				gf.configFile = meta.ConfigFile
			}
			setFlag("interactive", "true")
			if meta.NoStream {
				setFlag("no-stream", "true")
			}
			if meta.Voice {
				setFlag("voice", "true")
			}
			if meta.VoiceManual {
				setFlag("voice-manual", "true")
			}
			if meta.TTS {
				setFlag("tts", "true")
			}
			if meta.TTSSpeed > 0 {
				setFlag("tts-speed", fmt.Sprintf("%v", meta.TTSSpeed))
			}
			if meta.TTSDelay > 0 {
				setFlag("tts-delay", fmt.Sprintf("%v", meta.TTSDelay))
			}
			if meta.TTSModel != "" {
				setFlag("tts-model", meta.TTSModel)
			}
			if meta.WakeWord != "" {
				setFlag("wake-word", meta.WakeWord)
			}
			if meta.StopWord != "" {
				setFlag("stop-word", meta.StopWord)
			}
			if meta.System != "" {
				setFlag("system", meta.System)
			}
			if err := errors.Join(flagErrs...); err != nil {
				return err
			}
		}
	}

	// Nothing to do at all: no prompt source and no interactive mode, with a
	// terminal on stdin. Answer with the help before touching the config file
	// or the provider — bare `zop` in a terminal must not wait for input it
	// will never get, nor need the network to say hello (ding-6611b6ff).
	//
	// --resume has already forced --interactive above, so a resumed session
	// does not take this path.
	if len(args) == 0 && noPromptGiven(cmd) {
		return cmd.Help()
	}

	// Load config
	cfg, err := config.Load(gf.configFile)
	if err != nil {
		return err
	}

	// Resolve agent + provider + model
	agent, err := cfg.GetAgent(gf.agent)
	if err != nil {
		return err
	}
	provCfg, err := cfg.GetProvider(agent.Provider)
	if err != nil {
		return err
	}
	modelCfg, err := cfg.GetModel(agent.Model)
	if err != nil {
		return err
	}

	// Build provider
	prov, err := provider.New(gf.agent, cfg)
	if err != nil {
		return err
	}

	// Get available models from provider for pattern matching. The list is
	// cached on disk for 24h so an invocation does not pay a network round
	// trip every time (ding-fc914732).
	availableModels := listModelIDs(context.Background(), prov, agent.Provider)
	if gf.verbose {
		if availableModels != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "[zop] debug: got %d available models\n", len(availableModels))
		} else {
			fmt.Fprintln(cmd.ErrOrStderr(), "[zop] debug: no model list available (provider error, expired cache, or no models)")
		}
	}

	// Resolve model with pattern matching
	modelCfg, err = cfg.ResolveModel(agent.Model, availableModels)
	if err != nil {
		return err
	}
	if gf.verbose {
		fmt.Fprintf(cmd.ErrOrStderr(), "[zop] debug: resolved model ID: %s (original: %s)\n", modelCfg.ModelID, agent.Model)
	}

	// Initialize tools. The MCP servers are connected further down, and only
	// when tools are actually enabled for this run: spawning a child process
	// (or opening a connection) for tools that --no-tools/disable_tools/an
	// empty allow_list discards wasted a process per server and left it
	// running for the whole session (ding-6611b6ff).
	registry := tool.NewRegistry()
	policy := cfg.ToolPolicy
	if agent.ToolPolicy != nil {
		policy = *agent.ToolPolicy
	}
	checker, err := tool.NewPolicyChecker(policy)
	if err != nil {
		return fmt.Errorf("invalid tool policy: %w", err)
	}
	registry.Register(&tool.RunCommandTool{
		Policy: checker,
	})

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	if gf.debug {
		if err := os.Setenv("ZOP_DEBUG_VAD", "1"); err != nil {
			return fmt.Errorf("enabling debug diagnostics: %w", err)
		}
		if err := os.Setenv("ZOP_DEBUG_TTS", "1"); err != nil {
			return fmt.Errorf("enabling debug diagnostics: %w", err)
		}
	}

	if gf.verbose {
		fmt.Fprintf(errOut, "[zop] agent=%s provider=%s model=%s\n",
			gf.agent, agent.Provider, modelCfg.ModelID)
		if gf.debug {
			fmt.Fprintln(errOut, "[zop] debug diagnostics enabled (ZOP_DEBUG_VAD=1, ZOP_DEBUG_TTS=1)")
		}
	}

	voice, _ := cmd.Flags().GetBool("voice")
	voiceManual, _ := cmd.Flags().GetBool("voice-manual")
	voiceOut, _ := cmd.Flags().GetBool("tts")
	ttsSpeed, _ := cmd.Flags().GetFloat32("tts-speed")
	ttsDelay, _ := cmd.Flags().GetInt("tts-delay")
	ttsModel, _ := cmd.Flags().GetString("tts-model")
	wakeWord, _ := cmd.Flags().GetString("wake-word")
	stopWord, _ := cmd.Flags().GetString("stop-word")
	promptFlag, _ := cmd.Flags().GetString("prompt")
	interactive, _ := cmd.Flags().GetBool("interactive")

	applyTTSTimingOverrides(cfg, cmd.Flags(), ttsSpeed, ttsDelay)
	if ttsModel != "" {
		cfg.TTS.ModelName = ttsModel
	}

	if gf.debug {
		fmt.Fprintf(errOut, "[zop] debug: TTS settings: speed=%.2f delay=%dms model=%q\n",
			cfg.TTS.Speed, cfg.TTS.SafetyDelayMS, cfg.TTS.ModelName)
	}

	var speaker tts.Speaker
	if voiceOut {
		speaker, err = tts.NewSpeaker(cfg.TTS)
		if err != nil {
			return fmt.Errorf("initializing voice output: %w", err)
		}
		defer func() {
			_ = speaker.Wait()
			_ = speaker.Close()
		}()
	}

	promptChanged := cmd.Flags().Changed("prompt")
	if promptChanged && promptFlag == "" {
		return usageErrorf("--prompt requires an argument")
	}
	if voiceManual && !voice {
		return usageErrorf("cannot use --voice-manual without --voice")
	}
	if gf.verbose && voice && voiceManual {
		fmt.Fprintln(errOut, "[zop] voice mode: manual stop (Ctrl-D)")
	}

	readVoicePrompt := func() (string, error) {
		var progressFn func(string)
		if gf.verbose {
			fmt.Fprintln(errOut, "[zop] sending voice input to Whisper for transcription")
			progressFn = func(msg string) {
				fmt.Fprintf(errOut, "[zop] %s\n", msg)
			}
		}
		var (
			voicePrompt string
			rerr        error
		)
		if voiceManual {
			voicePrompt, rerr = whisper.RecordAndTranscribeManualWithProgress(progressFn)
		} else {
			voicePrompt, rerr = whisper.RecordAndTranscribeWithProgress(progressFn)
		}
		if rerr != nil {
			return "", rerr
		}
		voicePrompt = strings.TrimSpace(voicePrompt)
		if gf.verbose {
			fmt.Fprintf(errOut, "[zop] Whisper transcription complete (%d chars)\n", len(voicePrompt))
			fmt.Fprintf(errOut, "[zop] transcription: %s\n", voicePrompt)
		}
		return voicePrompt, nil
	}

	var initialPrompt string
	var templateSystemPrompt string
	switch {
	case voice:
		if promptFlag != "" {
			return usageErrorf("cannot use --voice with --prompt")
		}
		if len(args) > 0 {
			return usageErrorf("cannot use --voice with positional prompt arguments")
		}
		// If we have a wake word in interactive mode, don't record an initial prompt.
		// Let the loop handle it so we start in the "sleeping" state.
		if wakeWord == "" || !interactive {
			voicePrompt, rerr := readVoicePrompt()
			if rerr != nil {
				return fmt.Errorf("voice input: %w", rerr)
			}
			initialPrompt = voicePrompt
		}
	case promptFlag != "":
		initialPrompt, templateSystemPrompt = ResolvePromptTemplate(promptFlag, cfg, agent, modelCfg)
	case len(args) > 0:
		if !interactive {
			return usageErrorf("unexpected arguments: %s; use -p to provide a prompt, or pipe input via stdin", strings.Join(args, " "))
		}
		initialPrompt = strings.Join(args, " ")
	case !interactive:
		if isTerminal(cmd.InOrStdin()) {
			// Nothing to read a prompt from and stdin is a terminal: reading
			// it would block with no prompt on screen until the user guesses
			// Ctrl-D. Show the usage instead (ding-6611b6ff).
			return cmd.Help()
		}
		data, rerr := io.ReadAll(cmd.InOrStdin())
		if rerr != nil {
			return fmt.Errorf("reading stdin: %w", rerr)
		}
		initialPrompt = strings.TrimRight(string(data), "\n")
	}

	if !interactive && initialPrompt == "" {
		return usageErrorf("no prompt provided – pass -p, pipe via stdin, or use --voice")
	}

	// Build messages
	var messages []provider.Message

	// System prompt: template > CLI flag > agent config > model config
	systemOverride, _ := cmd.Flags().GetString("system")
	switch {
	case templateSystemPrompt != "":
		messages = append(messages, provider.Message{Role: "system", Content: templateSystemPrompt})
	case systemOverride != "":
		messages = append(messages, provider.Message{Role: "system", Content: systemOverride})
	case agent.SystemPrompt != "":
		messages = append(messages, provider.Message{Role: "system", Content: agent.SystemPrompt})
	case modelCfg.SystemPrompt != "":
		messages = append(messages, provider.Message{Role: "system", Content: modelCfg.SystemPrompt})
	}

	// Load ZOP.md instructions
	zopInstructions, err := config.LoadZopInstructions(gf.configFile)
	if err != nil {
		if gf.verbose {
			fmt.Fprintf(errOut, "[zop] warning: could not load ZOP.md: %v\n", err)
		}
	} else if zopInstructions != "" {
		messages = append(messages, provider.Message{Role: "system", Content: zopInstructions})
	}

	useTools := !gf.noTools && !agent.DisableTools && !cfg.DisableTools
	if useTools && !policy.ToolsAllowed() {
		if gf.verbose {
			fmt.Fprintln(errOut, "[zop] tools enabled but the tool policy allows nothing (empty allow_list and allow_all = false); disabling tools for this request")
		}
		useTools = false
	}

	if useTools {
		// MCP tools share the policy checker with the built-in run_command
		// tool, and their clients are released when the run ends.
		closeMCP := connectMCPServers(errOut, cfg.MCPServers, registry, checker, gf.verbose)
		defer closeMCP()

		messages = append(messages, provider.Message{
			Role:    "system",
			Content: "You have access to tools. Use them ONLY when explicitly required by the user's request or necessary to fulfill it. If you can provide a high-quality response without tools, do so.",
		})
	}

	// Keep the system-prompt slice so we can reset history when rotating to a
	// fresh session after hitting provider context limits.
	baseMessages := append([]provider.Message(nil), messages...)

	// Chat session
	chatName, _ := cmd.Flags().GetString("chat")
	autoChat := false
	var sessionMgr *chat.Manager
	if chatName != "" || interactive || resumeSession != "" {
		sessionMgr, err = chat.NewManager("")
		if err != nil {
			return err
		}
	}

	if resumeSession != "" {
		// Existence was verified and metadata applied before config load.
		chatName = resumeSession
	}

	if interactive && chatName == "" && resumeSession == "" {
		autoChat = true
		chatName, err = nextUniqueSessionName(sessionMgr, "auto-"+sanitizeSessionNamePart(gf.agent))
		if err != nil {
			return err
		}
		if gf.verbose {
			fmt.Fprintf(errOut, "[zop] started new interactive session %q\n", chatName)
		}
	}

	var historyPrompts []string
	if chatName != "" && sessionMgr != nil {
		history, herr := sessionMgr.Get(chatName)
		if herr != nil {
			return herr
		}
		// Strip system-role messages from loaded history: fresh system
		// prompt/ZOP.md/tool instructions are added below, and re-appending
		// the saved ones made the prompt grow on every resume (M10).
		messages = append(messages, WithoutSystemMessages(history)...)
		for _, msg := range history {
			if msg.Role == "user" && msg.Content != "" {
				historyPrompts = append(historyPrompts, msg.Content)
			}
		}
	}

	// Streaming (enabled by default)
	noStreamFlag := cmd.Flags().Changed("no-stream")
	noStream, _ := cmd.Flags().GetBool("no-stream")
	stream := !noStream
	if agent.Stream != nil && !noStreamFlag {
		stream = *agent.Stream
	}

	var streamFn func(string)
	if stream {
		streamFn = func(chunk string) {
			fmt.Fprint(out, chunk)
		}
	}

	// Warn (but don't hard-fail) when a provider expects an API key and none is set.
	// Providers like Ollama legitimately have no key requirement.
	if provCfg.APIKeyEnv != "" && provCfg.APIKey() == "" {
		fmt.Fprintf(errOut, "[zop] warning: environment variable %s is not set\n", provCfg.APIKeyEnv)
	}

	rolloverSession := func() error {
		if sessionMgr == nil {
			return fmt.Errorf("chat session manager is not initialized")
		}
		prefix := sanitizeSessionNamePart(chatName) + "-cont"
		if autoChat {
			prefix = "auto-" + sanitizeSessionNamePart(gf.agent)
		}
		newName, err := nextUniqueSessionName(sessionMgr, prefix)
		if err != nil {
			return err
		}
		chatName = newName
		messages = append([]provider.Message(nil), baseMessages...)
		if autoChat {
			if err := sessionMgr.SetLastAutoSession(gf.agent, chatName); err != nil {
				return err
			}
		}
		fmt.Fprintf(errOut, "[zop] context window reached; continuing in new session %q\n", chatName)
		return nil
	}

	sendPrompt := func(prompt string) error {
		if prompt == "" {
			return nil
		}
		for attempt := 0; attempt < 2; attempt++ {
			if gf.verbose {
				fmt.Fprintf(errOut, "[zop] sending text to AI (%d chars)\n", len(prompt))
			}
			var turnUsage provider.Usage
			content, updated, rerr := zopengine.Run(context.Background(), prov, registry, messages, prompt, zopengine.Options{
				Model:        modelCfg,
				Stream:       stream,
				StreamFunc:   streamFn,
				ToolsEnabled: useTools,
				// A turn stopped mid-stream still commits: the engine appends
				// the partial assistant reply to the transcript before calling
				// this, so the user's turn is not left dangling and the text the
				// user already watched survives a resume. This matches the web
				// controller (ding-859e2581).
				OnTurnAborted: func(aborted []provider.Message, _ error) error {
					messages = aborted
					if err := saveSessionTurn(sessionMgr, chatName, aborted); err != nil {
						return fmt.Errorf("saving stopped turn: %w", err)
					}
					return nil
				},
				Hooks: zopengine.Hooks{
					OnUsage: func(u provider.Usage) {
						turnUsage = turnUsage.Add(u)
					},
					OnAssistantTurn: func(c string) {
						if stream {
							fmt.Fprintln(out)
						} else {
							fmt.Fprintln(out, c)
						}
					},
					OnToolCall: func(name, args string) {
						if gf.verbose {
							fmt.Fprintf(errOut, "[zop] tool call: %s(%s)\n", name, args)
						}
					},
					OnToolResult: func(n int) {
						if gf.verbose {
							fmt.Fprintf(errOut, "[zop] tool result: %d chars\n", n)
						}
					},
					OnToolRound: func() {
						if stream {
							fmt.Fprintln(out, "[tool calling...]")
						}
					},
				},
			})
			if gf.verbose && !turnUsage.IsZero() {
				fmt.Fprintf(errOut, "[zop] tokens: %d in / %d out\n", turnUsage.InputTokens, turnUsage.OutputTokens)
			}
			if rerr != nil {
				if attempt == 0 && interactive && chatName != "" && sessionMgr != nil && isContextOverflowError(rerr) {
					if err := rolloverSession(); err != nil {
						return fmt.Errorf("rolling over context-limited session: %w", err)
					}
					continue
				}
				return rerr
			}

			if speaker != nil && content != "" {
				if err := speaker.Speak(context.Background(), content); err != nil {
					fmt.Fprintf(errOut, "[zop] warning: could not output voice: %v\n", err)
				}

				if gf.verbose {
					fmt.Fprint(errOut, "[zop] waiting for AI to finish speaking...")
				}
				_ = speaker.Wait()
				if gf.verbose {
					fmt.Fprintln(errOut, " done.")
				}

				if cfg.TTS.SafetyDelayMS > 0 {
					delay := time.Duration(cfg.TTS.SafetyDelayMS) * time.Millisecond
					fmt.Fprintf(errOut, "[zop] turn safety delay (%v)...\n", delay)
					time.Sleep(delay)
				}
			}

			messages = updated
			if err := saveSessionTurn(sessionMgr, chatName, messages); err != nil {
				fmt.Fprintf(errOut, "[zop] warning: could not save session: %v\n", err)
			}
			return nil
		}
		return fmt.Errorf("context rollover retry failed")
	}

	if initialPrompt != "" {
		if err := sendPrompt(initialPrompt); err != nil {
			return err
		}
	}

	if !interactive {
		return nil
	}

	// persistMetadata saves session metadata so a session can be resumed
	// even if the process never reaches a normal exit (e.g. the voice loop,
	// which runs until killed).
	persistMetadata := func() {
		if chatName != "" && sessionMgr != nil {
			meta := chat.SessionMetadata{
				SessionID:   chatName,
				Agent:       gf.agent,
				ConfigFile:  gf.configFile,
				Verbose:     gf.verbose,
				Debug:       gf.debug,
				NoTools:     gf.noTools,
				NoStream:    noStream,
				Voice:       voice,
				VoiceManual: voiceManual,
				TTS:         voiceOut,
				TTSSpeed:    cfg.TTS.Speed,
				TTSDelay:    cfg.TTS.SafetyDelayMS,
				TTSModel:    cfg.TTS.ModelName,
				WakeWord:    wakeWord,
				StopWord:    stopWord,
				System:      systemOverride,
				Interactive: true,
			}
			if err := sessionMgr.SaveMetadata(chatName, meta); err != nil {
				fmt.Fprintf(errOut, "[zop] warning: could not save session metadata: %v\n", err)
			}
			fmt.Fprintf(out, "To resume this session: zop --resume %s\n", chatName)
		}
	}

	if voice {
		// The voice loop has no normal exit path; persist metadata up front
		// so resumed voice sessions keep wake/stop-word/TTS settings (M12).
		persistMetadata()

		isAwake := wakeWord == "" // If no wake word, always awake
		for {
			if !isAwake && gf.verbose {
				fmt.Fprintf(errOut, "[zop] waiting for wake word %q...\n", wakeWord)
			}
			voicePrompt, rerr := readVoicePrompt()
			if rerr != nil {
				return fmt.Errorf("voice input: %w", rerr)
			}

			// Clean up transcription noise
			cleanPrompt := strings.ToLower(voicePrompt)
			if strings.Contains(cleanPrompt, "[blank_audio]") || strings.Contains(cleanPrompt, "[inaudible]") {
				continue
			}

			if wakeWord != "" || stopWord != "" {
				normPrompt := normalizeText(voicePrompt)

				if stopWord != "" && strings.Contains(normPrompt, normalizeText(stopWord)) {
					msg := "Stopping. Waiting for wake word."
					fmt.Fprintf(errOut, "[zop] %s\n", msg)
					if speaker != nil {
						_ = speaker.Speak(context.Background(), msg)
						_ = speaker.Wait()
					}
					isAwake = false
					continue
				}

				if wakeWord != "" && strings.Contains(normPrompt, normalizeText(wakeWord)) {
					msg := "Ready."
					fmt.Fprintf(errOut, "[zop] %s\n", msg)
					if speaker != nil {
						_ = speaker.Speak(context.Background(), msg)
						_ = speaker.Wait()
					}
					isAwake = true

					// Optional: remove wake word from prompt
					// This is tricky with normalized matching, so we just use the original
					// logic but skip if it was JUST the wake word.
					if normalizeText(voicePrompt) == normalizeText(wakeWord) {
						continue
					}
				}
			}

			if isAwake {
				if err := sendPrompt(voicePrompt); err != nil {
					return err
				}
			} else {
				if gf.debug {
					fmt.Fprintf(errOut, "[zop] debug: ignoring prompt (sleeping): %q\n", voicePrompt)
				}
			}
		}
	}

	lineReader := liner.NewLiner()
	defer lineReader.Close()
	lineReader.SetCtrlCAborts(true)

	for _, prompt := range historyPrompts {
		lineReader.AppendHistory(prompt)
	}

	for {
		line, rerr := lineReader.Prompt("> ")
		if rerr != nil {
			// Ctrl-C and end of input (Ctrl-D, or the end of a piped stdin)
			// are the two normal ways to leave the loop. Both are a clean
			// exit: the session metadata is still saved below (ding-6611b6ff).
			if errors.Is(rerr, liner.ErrPromptAborted) || errors.Is(rerr, io.EOF) {
				fmt.Fprintln(errOut)
				break
			}
			return fmt.Errorf("reading prompt: %w", rerr)
		}
		line = strings.TrimSpace(line)
		if line != "" {
			lineReader.AppendHistory(line)
			if err := sendPrompt(line); err != nil {
				return err
			}
		}
	}

	persistMetadata()

	return nil
}

// saveSessionTurn writes the transcript of the current turn to the named chat
// session. It is a no-op when the run has no session (no --chat/--resume), so
// callers do not have to re-check both values. Both the successful path and
// the stopped-turn path commit through here, so a resumed session always shows
// what the user saw.
//
// System-role messages are stripped before the write, like the web controller
// (SaveCurrentSession): the engine's transcript starts with a combined system
// message built from the config of that run, and saving it froze the prompt
// captured at the first send. The in-memory transcript keeps the prefix; a
// fresh one is rebuilt from the current config on every load (see the resume
// path in the run function).
func saveSessionTurn(sessionMgr *chat.Manager, chatName string, messages []provider.Message) error {
	if sessionMgr == nil || chatName == "" {
		return nil
	}
	return sessionMgr.Save(chatName, zopengine.WithoutSystemMessages(messages))
}

func sanitizeSessionNamePart(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "session"
	}
	s = sessionPartSanitizer.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		return "session"
	}
	return s
}

func nextUniqueSessionName(mgr *chat.Manager, prefix string) (string, error) {
	prefix = sanitizeSessionNamePart(prefix)
	const (
		timePartLen = len("20060102-150405")
		randPartLen = 4
		sepLen      = 2 // prefix-time-rand
		maxNameLen  = 65
	)
	maxPrefix := maxNameLen - timePartLen - randPartLen - sepLen
	if maxPrefix < 1 {
		maxPrefix = 1
	}
	if len(prefix) > maxPrefix {
		prefix = prefix[:maxPrefix]
	}

	for i := 0; i < 16; i++ {
		now := time.Now().UTC()
		candidate := fmt.Sprintf("%s-%s-%04x",
			prefix,
			now.Format("20060102-150405"),
			now.UnixNano()&0xffff,
		)
		exists, err := mgr.Exists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
		time.Sleep(time.Millisecond)
	}
	return "", fmt.Errorf("could not allocate unique session name for prefix %q", prefix)
}

func ResolvePromptTemplate(prompt string, cfg *config.Config, agent config.AgentConfig, modelCfg config.ModelConfig) (string, string) {
	prompt = strings.TrimSpace(prompt)
	var systemPrompt string

	// Check for @template syntax
	if strings.HasPrefix(prompt, "@") {
		rest := strings.TrimPrefix(prompt, "@")
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return prompt, ""
		}

		// Split into template name and input (first space separates template from args)
		var templateName, input string
		if idx := strings.IndexByte(rest, ' '); idx >= 0 {
			templateName = rest[:idx]
			input = strings.TrimSpace(rest[idx+1:])
		} else {
			templateName = rest
			input = ""
		}

		// Try to find template by name or alias
		t, err := cfg.GetTemplate(templateName)
		if err != nil {
			// Template not found, return as-is
			return prompt, ""
		}

		// Execute the template with the input. Env is built from the config
		// allowlist (same contract as the app templates), not from os.Environ:
		// a CLI prompt template could otherwise read every secret in the
		// environment (ding-0472908c).
		data := app.TemplateData{
			Input:  input,
			Config: cfg,
			Agent:  agent,
			Model:  modelCfg,
			Env:    app.TemplateEnv(cfg),
		}

		if t.Prompt != "" {
			if out, ok := renderTemplate("prompt", t.Prompt, data); ok {
				prompt = out
			}
		}

		// Also apply system prompt from template
		if t.SystemPrompt != "" {
			if out, ok := renderTemplate("system", t.SystemPrompt, data); ok {
				systemPrompt = out
			}
		}

		return prompt, systemPrompt
	}

	return prompt, ""
}

func isContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	needles := []string{
		"context length",
		"context window",
		"maximum context",
		"prompt is too long",
		"input is too long",
		"too many tokens",
		"token limit",
		"tokens exceed",
		"request too large",
		"max input tokens",
	}
	for _, needle := range needles {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// renderTemplate parses and executes a prompt template using the shared
// app.FuncMap, reporting parse/execute errors as warnings instead of
// silently dropping the template (M11).
func renderTemplate(name, tmplStr string, data app.TemplateData) (string, bool) {
	// Option("missingkey=zero") matches the app-side renderer: an environment
	// variable outside the config allowlist renders as an empty string, not
	// Go's default "<no value>" (ding-0472908c).
	tmpl, err := template.New(name).Funcs(app.TemplateFuncs()).Option("missingkey=zero").Parse(tmplStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[zop] warning: parsing %s template: %v\n", name, err)
		return "", false
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		fmt.Fprintf(os.Stderr, "[zop] warning: executing %s template: %v\n", name, err)
		return "", false
	}
	return buf.String(), true
}

// WithoutSystemMessages returns history minus system-role messages.
// Kept as a wrapper for compatibility; the implementation lives in the
// shared engine package.
func WithoutSystemMessages(history []provider.Message) []provider.Message {
	return zopengine.WithoutSystemMessages(history)
}
