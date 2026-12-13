//go:build fyne || android

package mobileui

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/BurntSushi/toml"
	"github.com/peterwwillis/zop/internal/fsutil"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/whisper"
)

const (
	statusIdle            = "Idle"
	statusListening       = "Listening"
	statusProcessing      = "Processing"
	statusReloadingConfig = "Reloading config…"
)

// recordAndTranscribe captures microphone audio and returns the transcript.
// It is a variable so tests can substitute a capture that needs no microphone
// or speech model.
var recordAndTranscribe = whisper.RecordAndTranscribe

// promptMicrophonePermission shows the microphone permission prompt and calls
// answer exactly once with the user's choice. It is a variable so tests can
// answer the prompt without a real dialog.
var promptMicrophonePermission = showMicrophonePermissionDialog

func showMicrophonePermissionDialog(parent fyne.Window, answer func(bool)) {
	dialog.NewConfirm("Microphone Access", "zop needs access to your microphone to transcribe audio.", answer, parent).Show()
}

// reloadControllerConfig reloads the controller configuration. It is a
// variable so tests can hold the reload open and observe the UI in between.
var reloadControllerConfig = func(controller *zopapp.Controller) error {
	return controller.ReloadConfig()
}

// reloadConfigAsync reloads the configuration off the UI thread. A first-time
// reload can download a TTS model and initialize speech synthesis, which takes
// minutes; running that on the UI thread freezes the app. busy is disabled for
// the duration and status shows progress text, then returns to its old text.
func reloadConfigAsync(controller *zopapp.Controller, busy fyne.Disableable, status *widget.Label, onDone func(error)) {
	previous := status.Text
	busy.Disable()
	status.SetText(statusReloadingConfig)
	go func() {
		err := reloadControllerConfig(controller)
		fyne.Do(func() {
			busy.Enable()
			status.SetText(previous)
			if onDone != nil {
				onDone(err)
			}
		})
	}()
}

// recordGuard serializes the microphone capture button. Without it, tapping
// Record twice before answering the permission prompt opens two prompts and
// starts two captures (two capture contexts and two model loads at once).
type recordGuard struct {
	mu        sync.Mutex
	pending   bool // the permission prompt is showing
	capturing bool // capture and transcription are running
}

// requestPermission claims the prompt slot. It reports false when a prompt is
// already showing or a capture is already running.
func (g *recordGuard) requestPermission() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending || g.capturing {
		return false
	}
	g.pending = true
	return true
}

// grantPermission turns a pending prompt into a running capture. It reports
// false when no prompt is pending or a capture is already running.
func (g *recordGuard) grantPermission() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.pending || g.capturing {
		return false
	}
	g.pending = false
	g.capturing = true
	return true
}

// cancelPermission releases the prompt slot when the user denies access.
func (g *recordGuard) cancelPermission() {
	g.mu.Lock()
	g.pending = false
	g.mu.Unlock()
}

// finishCapture releases the capture slot once transcription is done.
func (g *recordGuard) finishCapture() {
	g.mu.Lock()
	g.capturing = false
	g.pending = false
	g.mu.Unlock()
}

// isCapturing reports whether capture and transcription are running.
func (g *recordGuard) isCapturing() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.capturing
}

// NewWindow constructs the main Fyne window for the Android UI.
func NewWindow(app fyne.App, controller *zopapp.Controller) fyne.Window {
	window := app.NewWindow("zop")

	statusLabel := widget.NewLabelWithStyle(statusIdle, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	statusLabel.Wrapping = fyne.TextTruncate

	outputEntry := newDebounceMultiLineEntry()
	// Chat output wraps at word boundaries; the constructor's TruncateClip
	// default is intentionally overridden here (configEntry keeps the default).
	outputEntry.Wrapping = fyne.TextWrapWord
	outputEntry.Disable()

	outputScroll := container.NewVScroll(outputEntry)
	outputScroll.SetMinSize(fyne.NewSize(520, 320))

	buffer := newTranscriptBuffer(outputEntry, outputScroll)
	buffer.SetText(formatMessages(controller.Messages()))

	promptEntry := newDebounceEntry()
	promptEntry.SetPlaceHolder("Type a message and press Enter…")

	updateTitle := func() {
		window.SetTitle(fmt.Sprintf("zop (%s)", controller.ActiveAgent()))
	}
	updateTitle()

	setStatus := func(status string) {
		statusLabel.SetText(status)
	}

	appendWarning := func(warning string) {
		if warning == "" {
			return
		}
		buffer.AppendDirect(fmt.Sprintf("[zop] %s\n\n", warning))
	}

	voiceOutToggle := widget.NewCheck("TTS", nil)
	voiceOutToggle.OnChanged = func(enabled bool) {
		if !enabled {
			return
		}
		// Reloading can download the TTS model, so keep it off the UI thread.
		reloadConfigAsync(controller, voiceOutToggle, statusLabel, func(err error) {
			if err != nil {
				dialog.NewError(err, window).Show()
			}
		})
	}

	toolsToggle := widget.NewCheck("Tools", func(b bool) {
		controller.SetToolsEnabled(b)
	})
	toolsToggle.SetChecked(controller.ToolsEnabled())

	sendPrompt := func(prompt string) {
		prompt = strings.TrimSpace(prompt)
		if prompt == "" {
			return
		}
		promptEntry.Disable()
		setStatus(statusProcessing)
		buffer.AppendDirect(fmt.Sprintf("You: %s\nAssistant: ", prompt))
		appendWarning(controller.MissingAPIKeyWarning())

		go func() {
			var streamed bool
			ctx := context.Background()
			resp, sendErr := controller.SendPrompt(ctx, prompt, func(chunk string) {
				streamed = true
				buffer.Append(chunk)
			})
			fyne.Do(func() {
				if sendErr != nil {
					dialog.NewError(sendErr, window).Show()
				} else {
					if !streamed {
						buffer.AppendDirect(resp)
					}
					// Auto-speak if enabled
					if voiceOutToggle.Checked {
						go func() {
							_ = controller.WaitSpeaker()
							_ = controller.Speak(context.Background(), resp)
						}()
					}
				}
				buffer.AppendDirect("\n\n")
				promptEntry.Enable()
				promptEntry.SetText("")
				setStatus(statusIdle)
			})
		}()
	}

	promptEntry.OnSubmitted = sendPrompt

	configButton := widget.NewButtonWithIcon("", theme.SettingsIcon(), func() {
		showConfigWindow(app, window, controller, buffer, updateTitle)
	})

	agentButton := widget.NewButtonWithIcon("", theme.AccountIcon(), func() {
		showAgentDialog(window, controller, updateTitle, func() {
			buffer.SetText(formatMessages(controller.Messages()))
		})
	})

	copyButton := widget.NewButtonWithIcon("", theme.ContentCopyIcon(), func() {
		app.Clipboard().SetContent(buffer.Text())
		dialog.NewInformation("Copied", "Transcript copied to the clipboard.", window).Show()
	})

	clearButton := widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() {
		if err := controller.ClearSession(); err != nil {
			dialog.NewError(err, window).Show()
			return
		}
		buffer.Clear()
		setStatus(statusIdle)
	})

	sessionsButton := widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() {
		showSessionsDialog(window, controller, buffer, updateTitle)
	})

	recordButton := widget.NewButtonWithIcon("Record", theme.MediaRecordIcon(), nil)
	var record recordGuard

	startCapture := func() {
		recordButton.SetText("Stop")
		recordButton.SetIcon(theme.MediaStopIcon())
		setStatus(statusListening)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			text, rerr := recordAndTranscribe()
			fyne.Do(func() {
				record.finishCapture()
				recordButton.SetText("Record")
				recordButton.SetIcon(theme.MediaRecordIcon())
				setStatus(statusIdle)
				if rerr != nil {
					dialog.NewError(rerr, window).Show()
					return
				}
				promptEntry.SetText(strings.TrimSpace(text))
				window.Canvas().Focus(promptEntry)
			})
		}()
	}

	recordButton.OnTapped = func() {
		if record.isCapturing() {
			dialog.NewInformation("Recording", "Recording cannot be stopped while transcription is in progress. It will complete automatically once transcription finishes.", window).Show()
			return
		}
		// Claim the prompt slot before showing the prompt so a second tap here
		// cannot open a second prompt or start a second capture.
		if !record.requestPermission() {
			return
		}
		promptMicrophonePermission(window, func(ok bool) {
			if !ok {
				record.cancelPermission()
				return
			}
			if !record.grantPermission() {
				// A stale or repeated confirmation; a capture is already running.
				return
			}
			startCapture()
		})
	}

	topBar := container.NewHBox(statusLabel, layout.NewSpacer(), toolsToggle, voiceOutToggle, configButton)
	bottomBar := container.NewHBox(recordButton, layout.NewSpacer(), sessionsButton, clearButton, copyButton, agentButton)
	center := container.NewBorder(nil, promptEntry, nil, nil, outputScroll)
	content := container.NewBorder(topBar, bottomBar, nil, nil, center)

	window.SetContent(content)
	window.Resize(fyne.NewSize(680, 540))
	return window
}

func formatMessages(messages []provider.Message) string {
	var sb strings.Builder
	for _, msg := range messages {
		label := "Message"
		switch msg.Role {
		case "system":
			label = "System"
		case "user":
			label = "You"
		case "assistant":
			label = "Assistant"
		}
		if msg.Content == "" {
			continue
		}
		sb.WriteString(fmt.Sprintf("%s: %s\n\n", label, msg.Content))
	}
	return sb.String()
}

type transcriptBuffer struct {
	mu     sync.Mutex
	text   strings.Builder
	entry  *debounceEntry
	scroll *container.Scroll
}

func newTranscriptBuffer(entry *debounceEntry, scroll *container.Scroll) *transcriptBuffer {
	return &transcriptBuffer{
		entry:  entry,
		scroll: scroll,
	}
}

func (b *transcriptBuffer) Append(value string) {
	current := b.appendLocked(value)
	fyne.Do(func() {
		b.applyText(current)
	})
}

func (b *transcriptBuffer) AppendDirect(value string) {
	current := b.appendLocked(value)
	b.applyText(current)
}

func (b *transcriptBuffer) Clear() {
	b.mu.Lock()
	b.text.Reset()
	b.mu.Unlock()
	b.applyText("")
	b.scroll.ScrollToTop()
}

func (b *transcriptBuffer) SetText(value string) {
	b.mu.Lock()
	b.text.Reset()
	b.text.WriteString(value)
	b.mu.Unlock()
	b.applyText(value)
}

func (b *transcriptBuffer) Text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func (b *transcriptBuffer) appendLocked(value string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.text.WriteString(value)
	return b.text.String()
}

func (b *transcriptBuffer) applyText(value string) {
	b.entry.SetText(value)
	b.scroll.ScrollToBottom()
}

func showConfigWindow(app fyne.App, parent fyne.Window, controller *zopapp.Controller, buffer *transcriptBuffer, updateTitle func()) {
	cfgWindow := app.NewWindow("Configuration")
	path := controller.ConfigPath()
	pathLabel := widget.NewLabel(fmt.Sprintf("Config path: %s", path))
	pathLabel.Wrapping = fyne.TextWrapWord

	configEntry := newDebounceMultiLineEntry()
	configEntry.Wrapping = fyne.TextWrapWord

	loadConfig := func() {
		data, err := os.ReadFile(path)
		if err != nil {
			dialog.NewError(err, parent).Show()
			return
		}
		configEntry.SetText(string(data))
	}
	loadConfig()

	saveStatus := widget.NewLabel("")

	saveButton := widget.NewButtonWithIcon("Save", theme.DocumentSaveIcon(), nil)
	saveButton.OnTapped = func() {
		if err := validateConfigText(configEntry.Text); err != nil {
			dialog.NewError(fmt.Errorf("invalid config: %w", err), parent).Show()
			return
		}
		if err := fsutil.WriteFileAtomic(path, []byte(configEntry.Text), 0600); err != nil {
			dialog.NewError(err, parent).Show()
			return
		}
		// Reloading can download the TTS model; keep it off the UI thread.
		reloadConfigAsync(controller, saveButton, saveStatus, func(err error) {
			if err != nil {
				dialog.NewError(err, parent).Show()
				return
			}
			updateTitle()
			buffer.SetText(formatMessages(controller.Messages()))
			dialog.NewInformation("Saved", "Configuration saved and reloaded successfully.", cfgWindow).Show()
		})
	}
	reloadButton := widget.NewButtonWithIcon("Reload", theme.ViewRefreshIcon(), loadConfig)

	buttons := container.NewHBox(saveStatus, layout.NewSpacer(), reloadButton, saveButton)
	content := container.NewBorder(pathLabel, buttons, nil, nil, container.NewVScroll(configEntry))
	cfgWindow.SetContent(content)
	cfgWindow.Resize(fyne.NewSize(720, 520))
	cfgWindow.Show()
}

func showAgentDialog(parent fyne.Window, controller *zopapp.Controller, updateTitle func(), refreshTranscript func()) {
	agents := controller.AgentNames()
	if len(agents) == 0 {
		dialog.NewInformation("Agents", "No agents available in configuration.", parent).Show()
		return
	}

	selectWidget := widget.NewSelect(agents, nil)
	selectWidget.SetSelected(controller.ActiveAgent())

	items := []*widget.FormItem{
		widget.NewFormItem("Agent", selectWidget),
	}
	dialog.NewForm("Select Agent", "Apply", "Cancel", items, func(ok bool) {
		if !ok {
			return
		}
		if err := controller.SetAgent(selectWidget.Selected); err != nil {
			dialog.NewError(err, parent).Show()
			return
		}
		updateTitle()
		refreshTranscript()
	}, parent).Show()
}

func validateConfigText(text string) error {
	var raw config.RawConfig
	_, err := toml.Decode(text, &raw)
	return err
}

func showSessionsDialog(parent fyne.Window, controller *zopapp.Controller, buffer *transcriptBuffer, updateTitle func()) {
	sessions, err := controller.ListSessions()
	if err != nil {
		dialog.NewError(err, parent).Show()
		return
	}

	currentSession := controller.CurrentSession()

	if len(sessions) == 0 {
		dialog.NewInformation("Sessions", "No saved sessions found.", parent).Show()
		return
	}

	sessionList := widget.NewList(
		func() int { return len(sessions) },
		func() fyne.CanvasObject {
			label := widget.NewLabel("")
			label.Wrapping = fyne.TextWrapWord
			return label
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			obj.(*widget.Label).SetText(sessions[id])
		},
	)
	sessionList.Resize(fyne.NewSize(400, 300))

	// The dialog owns its own window: closing the dialog must never close the
	// main application window.
	win := fyne.CurrentApp().NewWindow("Sessions")

	var selectedSession string
	sessionList.OnSelected = func(id widget.ListItemID) {
		selectedSession = sessions[id]
	}

	buttons := container.NewHBox(
		widget.NewButton("Switch", func() {
			if selectedSession == "" {
				return
			}
			if selectedSession == currentSession {
				dialog.NewInformation("Sessions", "Already on this session.", parent).Show()
				return
			}
			if err := controller.SwitchSession(selectedSession); err != nil {
				dialog.NewError(err, parent).Show()
				return
			}
			updateTitle()
			buffer.SetText(formatMessages(controller.Messages()))
			dialog.NewInformation("Sessions", fmt.Sprintf("Switched to session: %s", selectedSession), parent).Show()
		}),
		widget.NewButton("Delete", func() {
			if selectedSession == "" {
				return
			}
			if selectedSession == currentSession {
				dialog.NewInformation("Sessions", "Cannot delete the current session.", parent).Show()
				return
			}
			dialog.NewConfirm("Delete Session", fmt.Sprintf("Delete session %q?", selectedSession), func(ok bool) {
				if !ok {
					return
				}
				if err := controller.DeleteSession(selectedSession); err != nil {
					dialog.NewError(err, parent).Show()
					return
				}
				sessions, _ = controller.ListSessions()
				if len(sessions) == 0 {
					dialog.NewInformation("Sessions", "No more saved sessions.", parent).Show()
					return
				}
				sessionList.Length = func() int { return len(sessions) }
				sessionList.Refresh()
			}, parent).Show()
		}),
		widget.NewButton("Close", func() {
			win.Close()
		}),
	)

	content := container.NewBorder(
		widget.NewLabel(fmt.Sprintf("Current: %s", currentSession)),
		buttons,
		nil, nil,
		sessionList,
	)

	win.SetContent(content)
	win.Resize(fyne.NewSize(440, 380))
	win.Show()
}
