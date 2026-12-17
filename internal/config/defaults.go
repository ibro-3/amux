package config

// Default returns the built-in configuration used when no file exists or a
// field is omitted.
func Default() Config {
	return Config{
		Defaults: Defaults{
			Prefix:            "C-a",
			RetentionSessions: 20,
			RetentionBytes:    500 << 20,
			AttachReplay:      2 << 20,
		},
	}
}
