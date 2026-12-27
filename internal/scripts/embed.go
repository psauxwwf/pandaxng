// Package scripts embeds the PandaScript parsers in the Go executable.
package scripts

import "embed"

// Parsers contains common.js and the per-engine parsers under engines/.
//
//go:embed common.js engines/*.js
var Parsers embed.FS
