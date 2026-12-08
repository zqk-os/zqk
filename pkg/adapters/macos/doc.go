// Package macos adapts host-level message delivery on Darwin.
//
// ClipboardPasteAdapter pastes via pbcopy and System Events AppleScript
// keystrokes into a named target app (default Cursor / ZQK_IDE_PASTE_APP /
// renderDetails["target_app"]). It refuses to emit keystrokes when a terminal
// (or any non-target process) is frontmost — blind frontmost paste mistargets
// shells. Host membrane only; fails closed on non-darwin GOOS.
// Live pbcopy/osascript is also refused while the process is under test
// (or bound to a test root) unless a NewCommand stub is injected.
package macos

// BLI-1796717316770255500-facffc7b / PRI-1796717286761753000-a2d25918: test isolation for host paste.
