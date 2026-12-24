package main

import (
	"cmp"
	"fmt"
	"os"
	"strings"
)

// v3Access holds the runtime addresses and credential files injected by Mikan v3
// (either in a container via /run/mikan/* or in an external process via *_FILE env vars).
type v3Access struct {
	apiURL        string // MIKAN_API
	botAPIURL     string // MIKAN_BOT_API
	iid           string // MIKAN_IID (optional informational)
	bootstrapFile string // MIKAN_BOOTSTRAP_FILE or /run/mikan/bootstrap
	botTokenFile  string // MIKAN_BOT_TOKEN_FILE or /run/mikan/bot_token
	botToken      string // contents of botTokenFile (<n>:mbt_...)
}

func accessOfEnv() (v3Access, error) {
	ac := v3Access{
		apiURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("MIKAN_API")), "/"),
		botAPIURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("MIKAN_BOT_API")), "/"),
		iid:           strings.TrimSpace(os.Getenv("MIKAN_IID")),
		bootstrapFile: cmp.Or(strings.TrimSpace(os.Getenv("MIKAN_BOOTSTRAP_FILE")), "/run/mikan/bootstrap"),
		botTokenFile:  cmp.Or(strings.TrimSpace(os.Getenv("MIKAN_BOT_TOKEN_FILE")), "/run/mikan/bot_token"),
	}
	if ac.apiURL == "" {
		return v3Access{}, fmt.Errorf("MIKAN_API is not set")
	}
	if ac.botAPIURL == "" {
		ac.botAPIURL = ac.apiURL
	}
	if raw, err := os.ReadFile(ac.botTokenFile); err != nil {
		return v3Access{}, fmt.Errorf("read bot token %s: %w", ac.botTokenFile, err)
	} else {
		ac.botToken = strings.TrimSpace(string(raw))
	}
	if ac.botToken == "" {
		return v3Access{}, fmt.Errorf("bot token file %s is empty", ac.botTokenFile)
	}
	return ac, nil
}
