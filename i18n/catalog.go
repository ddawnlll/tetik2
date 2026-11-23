// Package i18n embeds the owner-facing Turkish localization catalog.
package i18n

import (
	_ "embed"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

//go:embed tr.toml
var turkish []byte

var catalog = sync.OnceValue(func() map[string]any {
	var text map[string]any
	if err := toml.Unmarshal(turkish, &text); err != nil {
		panic("invalid embedded Turkish catalog: " + err.Error())
	}
	return text
})

// Console returns the operator-facing message assigned to key.
func Console(key string) string {
	section, _ := catalog()["console"].(map[string]any)
	if value, ok := section[key].(string); ok {
		return value
	}
	return "console." + key
}
