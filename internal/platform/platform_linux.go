package platform

import "path/filepath"

const noun = "computer"

// Linux follows the XDG base directory layout.
func dataDir() string { return filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "rota") }
func logDir() string  { return filepath.Join(xdg("XDG_STATE_HOME", ".local/state"), "rota") }
