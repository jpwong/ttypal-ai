// Package ttypal holds repository-level assets that are embedded into the core
// binary.
//
// The AI skill lives at .agents/skills/ttypal/SKILL.md so agent harnesses can
// read it straight from a checkout. A package at the module root is the only
// place `go:embed` can name that dot-directory: patterns inside
// internal/... may not contain "..". Keeping the file here avoids a second copy
// that would drift from the one the harnesses read.
package ttypal

import _ "embed"

// SkillMarkdown is the ttypal agent skill installed by `ttypal skill install`.
//
//go:embed .agents/skills/ttypal/SKILL.md
var SkillMarkdown string
