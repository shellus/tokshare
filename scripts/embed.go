// Package scripts 内嵌跨平台一行安装脚本，随服务端二进制版本一起分发。
package scripts

import _ "embed"

// InstallSH 是 Linux / macOS 安装脚本（scripts/install.sh）。
//
//go:embed install.sh
var InstallSH []byte

// InstallPS1 是 Windows PowerShell 安装脚本（scripts/install.ps1）。
//
//go:embed install.ps1
var InstallPS1 []byte
