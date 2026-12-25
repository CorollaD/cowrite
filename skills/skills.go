// Package skills carries the skills that ship with cowrite: one that teaches
// an outside assistant to work with it over MCP, and the hub's, which shape
// how cowrite's own AI writes.
package skills

import "embed"

//go:embed cowrite/SKILL.md
var Cowrite string

// Hub holds hub/<name>/SKILL.md for each skill offered in the app.
//
//go:embed hub
var Hub embed.FS
