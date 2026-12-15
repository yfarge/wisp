package api

import (
	"net/http"
	"strings"

	"wisp/lib/wire"
)

// configFailed starts the error of a config.toml that doesn't decode, as
// wispd's LoadConfig gives it; the report's Error is the rest.
const configFailed = "failed to load config: "

// config is GET /v1/config: config.toml as it reads at the request
// (LoadConfig, never the config chore's copy), for the CLI to say its
// warnings and trust its tasks folder. A file that doesn't decode is the
// report's Error: the decoder's own, without configFailed.
func (d Deps) config(w http.ResponseWriter, r *http.Request) {
	cfg, warnings, err := d.loadConfig()
	switch {
	case err == nil:
		d.reply(w, wire.ConfigReport{TasksDir: cfg.Task.TasksDir, Warnings: warnings}, nil)
	case strings.HasPrefix(err.Error(), configFailed):
		d.reply(w, wire.ConfigReport{Error: strings.TrimPrefix(err.Error(), configFailed)}, nil)
	default: // this wispd reads no config
		d.reply(w, nil, err)
	}
}
