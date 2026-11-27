// Package web 内嵌前端资源，使程序编译为单个可执行文件即可运行。
package web

import "embed"

// FS 包含 static/（CSS、JS、图标）与 templates/（页面模板）
//
//go:embed static templates
var FS embed.FS
