// assets 以文件形式保存 Web 界面的前端资源，随二进制内嵌分发
//
// 样式、脚本与页面模板分别放独立文件，由 //go:embed 内嵌，不写进 Go 源码
// 运行时不读取磁盘文件，套件与便携包只靠二进制本身就能展示页面
package assets

import (
	_ "embed"
	"strings"
)

// pageCSS 是两个页面共用的样式表文件
//
//go:embed page.css
var pageCSS string

// helperJS 是两个页面共用的前端函数文件
//
//go:embed helper.js
var helperJS string

// worldMapJS 是服务端展示页用的世界底图与落点文件，由 platforms/make-map.ps1 生成
//
//go:embed worldmap.js
var worldMapJS string

// statusJS 是服务端展示页的前端脚本文件
//
//go:embed status.js
var statusJS string

// clientJS 是客户端配置页的前端脚本文件
//
//go:embed client.js
var clientJS string

// clientPage 是客户端配置管理页模板文件，{{TITLE}} 与 {{BASE}} 为待替换的占位符
//
//go:embed client.html
var clientPage string

// statusPage 是服务端对外公开的匿名展示页模板文件
//
//go:embed status.html
var statusPage string

// PageStyle 是页面共用的样式表，已去掉文件首尾空行便于直接嵌在 style 标签之间
var PageStyle = strings.TrimSpace(pageCSS)

// HelperJS 是页面共用的前端函数，已去掉文件首尾空行
var HelperJS = strings.TrimSpace(helperJS)

// ClientPage 是客户端配置管理页模板，含待替换的占位符
var ClientPage = clientPage

// StatusPage 是服务端对外公开的匿名展示页模板，含待替换的占位符
var StatusPage = statusPage

// WorldMapJS 是服务端展示页的世界底图与落点，已去掉文件首尾空行
var WorldMapJS = strings.TrimSpace(worldMapJS)

// StatusJS 是服务端展示页的前端脚本，已去掉文件首尾空行
var StatusJS = strings.TrimSpace(statusJS)

// ClientJS 是客户端配置页的前端脚本，已去掉文件首尾空行
var ClientJS = strings.TrimSpace(clientJS)
