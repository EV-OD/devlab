// Package devlab carries the lab's content and the built website inside the
// binary, so a deploy is a single file.
package devlab

import "embed"

// Tasks holds tasks/NN-name/TASK.md, one ticket per directory.
//
//go:embed all:tasks
var Tasks embed.FS

// Web holds the built UI (web/dist, produced by `pnpm build` in web/).
//
//go:embed all:web/dist
var Web embed.FS
