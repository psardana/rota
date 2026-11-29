package store

// modernc.org/sqlite is SQLite translated to Go: no C compiler is needed, so
// Rota cross-builds for every OS and architecture from any machine.
import _ "modernc.org/sqlite" // registers "sqlite"

const driverName = "sqlite"
