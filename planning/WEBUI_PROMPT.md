I want you to create a ChatGPT-like web app, so I can use a browser to chat with an LLM.

The server-side code should be in Go. The web frontend should be as simple as possible, while still allowing the following requirements.

We already have a web UI for a native Android app. We should probably try to unify the general look and functionality of both the
Android app, and the web app UI.

General web app requirements:
 - Must work on Chrome and Firefox, on Linux, Windows, MacOS, iOS, and Android.
 - Should try to use the oldest, simplest methods to retain backwards compatibility and simplicity.
 - Should allow a 'mobile view' and a 'desktop view'.
 - Should allow a 'dark mode' and 'light mode' (by default, based on system setting).
 - Should support users and groups, simple username/password login, persist session with cookies, but expire cookies once session is 2 weeks old.

Web Application functionality requirements:
 - Should allow a lefthand-side pane that shows chats nested in folders.
 - Should have a righthand-side pane which is the chat window.
 - Should allow selecting the AI model in the chat window so user can change model at will and continue session with new model.
 - Should allow changing 'thinking' option for the model.
 - Should allow hiding or showing the thinking tokens of the model.
 - Should allow tools (like command execution, code execution (python), web search) to be selected in a little menu connected to the chat input box.
 - Should support all the basic Zop functionality, settings, etc. Speech to text, text to speech, and any other features deemed relevant.
 - Configuration of the settings should be possible in a 'Settings' menu, so the user doesn't have to edit a config file by hand.
