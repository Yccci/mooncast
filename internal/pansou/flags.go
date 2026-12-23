package pansou

import "strings"

// SettingEnabled treats empty as on. Only "0" / "false" turn a drive off.
func SettingEnabled(v string) bool {
	s := strings.TrimSpace(v)
	return s != "0" && !strings.EqualFold(s, "false")
}
