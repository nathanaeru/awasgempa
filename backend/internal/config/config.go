package config

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type Config struct {
	Port        string
	MongoURI    string
	MongoDB     string
	RegionsFile string
	// EvacuationRulesFile optionally overrides the embedded evacuation rules.
	EvacuationRulesFile string
	Origins             []string
}

func Load(getenv func(string) string) (Config, error) {
	c := Config{Port: getenv("PORT"), MongoURI: getenv("MONGO_URI"), MongoDB: getenv("MONGO_DB"), RegionsFile: getenv("REGIONS_FILE"), EvacuationRulesFile: getenv("EVACUATION_RULES_FILE")}
	if c.Port == "" {
		c.Port = "8000"
	}
	port, err := strconv.Atoi(c.Port)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != c.Port {
		return Config{}, errors.New("PORT must be a canonical integer in 1..65535")
	}
	if strings.TrimSpace(c.MongoURI) != c.MongoURI || (!strings.HasPrefix(c.MongoURI, "mongodb://") && !strings.HasPrefix(c.MongoURI, "mongodb+srv://")) {
		return Config{}, errors.New("MONGO_URI must be configured as a MongoDB connection URI")
	}
	if c.MongoDB == "" {
		c.MongoDB = "earthquake_db"
	}
	if len(c.MongoDB) > 63 || strings.ContainsAny(c.MongoDB, `/\. "$*<>:|?`) || strings.IndexFunc(c.MongoDB, unicode.IsControl) >= 0 {
		return Config{}, errors.New("MONGO_DB has an invalid database name")
	}
	if mode := getenv("NOTIFICATIONS_MODE"); mode != "" && mode != "off" {
		return Config{}, errors.New("NOTIFICATIONS_MODE must be off until notification rollout is implemented")
	}
	if raw := getenv("CORS_ORIGINS"); raw != "" {
		if len(raw) > 4096 {
			return Config{}, errors.New("CORS_ORIGINS exceeds limit")
		}
		seen := map[string]bool{}
		for _, item := range strings.Split(raw, ",") {
			item = strings.TrimSpace(item)
			u, err := url.Parse(item)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || item != u.Scheme+"://"+u.Host || strings.Contains(u.Host, "*") {
				return Config{}, errors.New("CORS_ORIGINS must contain exact HTTP(S) origins")
			}
			if !seen[item] {
				c.Origins = append(c.Origins, item)
				seen[item] = true
			}
		}
	}
	return c, nil
}
