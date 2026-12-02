package notify

// notifyArgs are the arguments of org.freedesktop.Notifications.Notify
// (signature susssasa{sv}i): app name, replaces id, icon, summary, body,
// actions, hints and expire timeout (-1: the server decides).
func notifyArgs(title, text string) []any {
	return []any{"Rota", uint32(0), "", title, text, []string{}, map[string]any{}, int32(-1)}
}
