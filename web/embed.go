// Package web 内嵌前端构建产物（web/dist）。
package web

import "embed"

// DistFS 内嵌 web/dist 目录；仅存在 .gitkeep 占位时也可通过构建。
//
//go:embed all:dist
var DistFS embed.FS
