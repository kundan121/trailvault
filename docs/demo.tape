# Records docs/demo.gif with https://github.com/charmbracelet/vhs against the
# synthetic fixtures in testdata/ (no real sessions). See docs/demo.md.

Output docs/demo.gif

Set Shell "bash"
Set FontSize 15
Set Width 1280
Set Height 720
Set Padding 16
Set TypingSpeed 60ms

Hide
Type "export PATH=$PWD/dist/demo:$PATH TRAILVAULT_DB=/tmp/demo.db" Enter
Type "trailvault index --claude-dir testdata/sessions/claude --codex-dir testdata/sessions/codex >/dev/null" Enter
Type "clear" Enter
Sleep 500ms
Show

Type "trailvault tui --no-index" Sleep 400ms Enter
Sleep 2s

Type "snapshot path" Sleep 1.5s
Down Sleep 1.2s
PageDown Sleep 1.2s
Enter Sleep 1.5s
Down@120ms 12 Sleep 1s
Type "q" Sleep 800ms

Escape Sleep 600ms
Type "agent:codex" Sleep 1.5s
Down Sleep 1s
Down Sleep 1.5s

Ctrl+C
Sleep 500ms
