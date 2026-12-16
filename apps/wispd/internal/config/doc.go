// Package config decodes config.toml for wispd, the composition root:
// Decode has each domain decode its own section (Sections), in a fixed
// order, then writes the warnings, a line each (unknown keys, and keys a
// section ignores). compose reads config.toml through it as wispd starts,
// in its config chore, and once per command; wispd answers GET /v1/config
// from that read, so no app reads config.toml itself.
//
// Config, Load and LoadFromPath give the sections as one flat struct, the
// shape commands read before each domain had its own section. Only
// RunPurge (wisp _purge) still calls Load, and it could take Decode's
// sections instead. LoadFromPath prints each warning to stderr once per
// process (warnOnce).
package config
