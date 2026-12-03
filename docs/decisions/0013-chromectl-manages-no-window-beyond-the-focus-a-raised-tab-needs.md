# 0013: chromectl manages no window beyond the focus a raised tab needs

A window is a place to open a tab into, and raising a tab focuses its window, because a tab that
is active in an unfocused window is not raised. chromectl has no window command, and opens a
window only where `group activate` finds no normal window for a new group.

Rejected: commands that move, resize, close or list windows, because the window manager owns
windows, and wctl (<https://github.com/carlo9890/gnome-window-control>) does that for every
window, not only Chrome's.
