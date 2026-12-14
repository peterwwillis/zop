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

// promptPlaceholder is the placeholder text of the prompt entry.
const promptPlaceholder = "Type a message and press Enter…"

const (
	statusIdle            = "Idle"
	statusListening       = "Listening"
	statusTranscribing    = "Transcribing…"
	statusProcessing      = "Processing"
	statusReloadingConfig = "Reloading config…"
	statusToolRound       = "Using tools…"
)

// recordAndTranscribe captures microphone audio and returns the transcript. It
// reports capture progress through its callback: the capture library sends a
// message when the recording stops and transcription starts, so the UI can show
// that the device is no longer listening. It is a variable so tests can
// substitute a capture that needs no microphone or speech model.
var recordAndTranscribe = whisper.RecordAndTranscribeWithProgress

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

// disableControllerTTS releases the controller's TTS speaker. It is a variable
// so tests can observe the TTS toggle-off path without a speech model.
var disableControllerTTS = func(controller *zopapp.Controller) {
	controller.DisableTTS()
}

// sendPromptWithStatus sends a prompt, streams the reply text through stream,
// and reports transient progress notices (tool rounds) through status. It is a
// variable so tests can drive the send path without a provider.
var sendPromptWithStatus = func(controller *zopapp.Controller, ctx context.Context, prompt string, stream, status func(string)) (string, error) {
	return controller.SendPromptWithStatus(ctx, prompt, stream, status)
}

// toolRoundStatus maps a controller status notice to the text the status label
// shows. A notice is progress feedback only, never reply text, so it stays out
// of the transcript (where auto-TTS would read it aloud).
func toolRoundStatus(notice string) string {
	if notice == "tool round" {
		return statusToolRound
	}
	return notice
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

// NewController builds the controller for the mobile app.
//
// TTS is enabled at construction, like the web and CLI paths do. Without that
// option the controller never creates a speaker, so the UI's TTS toggle can
// never speak.
func NewController(configPath string) (*zopapp.Controller, error) {
	return zopapp.NewController(configPath, "", "", zopapp.WithTTS(true))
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
	promptEntry.SetPlaceHolder(promptPlaceholder)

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
			// Turning the toggle off must release the speaker the config reload
			// built, or the TTS model stays loaded for the rest of the session.
			// Closing a speaker is cheap, so it stays on the UI thread; turning
			// the toggle back on reloads the config below, which builds the
			// speaker again.
			disableControllerTTS(controller)
			return
		}
		// Reloading can download the TTS model, so keep it off the UI thread.
		reloadConfigAsync(controller, voiceOutToggle, statusLabel, func(err error) {
			if err != nil {
				dialog.NewError(err, window).Show()
			}
		})
	}

	// The toggle writes disable_tools to the config file, so the choice survives
	// a UI rebuild. A failed write is shown as a warning in the transcript: the
	// switch still works for this session, so it must not block the UI.
	toolsToggle := widget.NewCheck("Tools", func(b bool) {
		appendWarning(applyToolsToggle(controller, b))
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
			// A tool round is transient progress, not reply text: show it in the
			// status label so the user can see what the assistant is waiting on.
			status := func(notice string) {
				fyne.Do(func() { setStatus(toolRoundStatus(notice)) })
			}
			resp, sendErr := sendPromptWithStatus(controller, ctx, prompt, func(chunk string) {
				streamed = true
				fyne.Do(func() {
					// Reply text arrived: the tool round is over, so drop its
					// progress text instead of leaving it up until the end.
					if statusLabel.Text == statusToolRound {
						setStatus(statusProcessing)
					}
				})
				buffer.Append(chunk)
			}, status)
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
			// Capture progress arrives on this goroutine, so marshal the status
			// update to the UI thread. The progress messages themselves are
			// developer-facing, so the UI shows one fixed status instead.
			progress := func(string) {
				fyne.Do(func() { setStatus(statusTranscribing) })
			}
			text, rerr := recordAndTranscribe(progress)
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

// formatMessages renders the transcript for the mobile view. Only real
// conversation turns are user-facing: the in-memory transcript also carries a
// fresh system prefix (agent prompt, ZOP.md, tool-use notice) and tool-role
// traffic, and showing those would put the user's private instruction set on
// the phone screen. The web API filters the same way (ding-1bd4ec0d).
func formatMessages(messages []provider.Message) string {
	var sb strings.Builder
	for _, msg := range messages {
		var label string
		switch msg.Role {
		case "user":
			label = "You"
		case "assistant":
			label = "Assistant"
		default:
			continue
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

// sessionsDialog is the sessions window together with the state its Switch and
// Delete buttons act on.
//
// It exists so the button actions are reachable from tests: a rendered list
// selection cannot be tapped from a test, but the selected name can be set.
type sessionsDialog struct {
	// win is the sessions window. Dialogs shown while this window is up attach
	// to it: it is on top, so a dialog parented to the main window can appear
	// behind the sessions window on platforms that stack windows independently.
	win         fyne.Window
	controller  *zopapp.Controller
	buffer      *transcriptBuffer
	updateTitle func()
	list        *widget.List
	currentText *widget.Label

	sessions []string
	current  string
	selected string
}

func showSessionsDialog(parent fyne.Window, controller *zopapp.Controller, buffer *transcriptBuffer, updateTitle func()) *sessionsDialog {
	sessions, err := controller.ListSessions()
	if err != nil {
		dialog.NewError(err, parent).Show()
		return nil
	}

	if len(sessions) == 0 {
		dialog.NewInformation("Sessions", "No saved sessions found.", parent).Show()
		return nil
	}

	// The dialog owns its own window: closing the dialog must never close the
	// main application window.
	d := &sessionsDialog{
		win:         fyne.CurrentApp().NewWindow("Sessions"),
		controller:  controller,
		buffer:      buffer,
		updateTitle: updateTitle,
		sessions:    sessions,
		current:     controller.CurrentSession(),
	}

	d.list = widget.NewList(
		func() int { return len(d.sessions) },
		func() fyne.CanvasObject {
			label := widget.NewLabel("")
			label.Wrapping = fyne.TextWrapWord
			return label
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			obj.(*widget.Label).SetText(d.sessions[id])
		},
	)
	d.list.Resize(fyne.NewSize(400, 300))
	d.list.OnSelected = func(id widget.ListItemID) {
		d.selected = d.sessions[id]
	}

	d.currentText = widget.NewLabel(d.currentTextString())

	buttons := container.NewHBox(
		widget.NewButton("Switch", d.switchSelected),
		widget.NewButton("Delete", d.deleteSelected),
		widget.NewButton("Close", d.win.Close),
	)

	content := container.NewBorder(d.currentText, buttons, nil, nil, d.list)

	d.win.SetContent(content)
	d.win.Resize(fyne.NewSize(440, 380))
	d.win.Show()
	return d
}

func (d *sessionsDialog) currentTextString() string {
	return fmt.Sprintf("Current: %s", d.current)
}

func (d *sessionsDialog) setCurrent(name string) {
	d.current = name
	if d.currentText != nil {
		d.currentText.SetText(d.currentTextString())
	}
}

func (d *sessionsDialog) switchSelected() {
	if d.selected == "" {
		return
	}
	if d.selected == d.current {
		d.notify("Sessions", "Already on this session.")
		return
	}
	if err := d.controller.SwitchSession(d.selected); err != nil {
		d.showError(err)
		return
	}
	d.setCurrent(d.selected)
	d.updateTitle()
	d.buffer.SetText(formatMessages(d.controller.Messages()))
	d.notify("Sessions", fmt.Sprintf("Switched to session: %s", d.selected))
}

func (d *sessionsDialog) deleteSelected() {
	if d.selected == "" {
		return
	}
	if d.selected == d.current {
		d.notify("Sessions", "Cannot delete the current session.")
		return
	}
	dialog.NewConfirm("Delete Session", fmt.Sprintf("Delete session %q?", d.selected), func(ok bool) {
		if !ok {
			return
		}
		if err := d.controller.DeleteSession(d.selected); err != nil {
			d.showError(err)
			return
		}
		d.reloadSessions()
	}, d.win).Show()
}

// reloadSessions refreshes the list after a deletion, on the sessions window.
func (d *sessionsDialog) reloadSessions() {
	sessions, err := d.controller.ListSessions()
	if err != nil {
		d.showError(err)
		return
	}
	d.sessions = sessions
	if len(d.sessions) == 0 {
		d.notify("Sessions", "No more saved sessions.")
		return
	}
	d.list.Length = func() int { return len(d.sessions) }
	d.list.Refresh()
}

func (d *sessionsDialog) notify(title, message string) {
	dialog.NewInformation(title, message, d.win).Show()
}

func (d *sessionsDialog) showError(err error) {
	dialog.NewError(err, d.win).Show()
}
