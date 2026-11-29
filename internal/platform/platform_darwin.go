package platform

import "path/filepath"

const noun = "Mac"

func dataDir() string { return filepath.Join(home(), "Library", "Application Support", "Rota") }
func logDir() string  { return filepath.Join(home(), "Library", "Logs", "Rota") }
