package config

import "testing"

func TestLoad(t *testing.T) {
	vals := map[string]string{"MONGO_URI": "mongodb://localhost:27017", "CORS_ORIGINS": "http://localhost:5173, https://example.net,http://localhost:5173", "EVACUATION_RULES_FILE": "/config/evacuation_rules.json"}
	cfg, err := Load(func(k string) string { return vals[k] })
	if err != nil || cfg.Port != "8000" || cfg.MongoDB != "earthquake_db" || len(cfg.Origins) != 2 || cfg.EvacuationRulesFile != "/config/evacuation_rules.json" {
		t.Fatalf("unexpected config: %#v, %v", cfg, err)
	}
	for _, tt := range []struct{ name, key, value string }{
		{"database missing", "MONGO_URI", ""}, {"port overflow", "PORT", "65536"}, {"wrong scheme", "MONGO_URI", "http://127.0.0.1"}, {"invalid database name", "MONGO_DB", "demo/x"},
		{"origin wildcard", "CORS_ORIGINS", "*"}, {"origin null", "CORS_ORIGINS", "null"}, {"origin with path", "CORS_ORIGINS", "https://example.net/"}, {"origin with userinfo", "CORS_ORIGINS", "https://demo@example.net"},
		{"firebase not implemented", "NOTIFICATIONS_MODE", "fcm"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(func(k string) string {
				if k == tt.key {
					return tt.value
				}
				return vals[k]
			}); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}
