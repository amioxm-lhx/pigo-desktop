// Command go-mini is the P0 acceptance fixture for Repo Wiki.
// 中文注释：会话摘要模块把长对话压缩成简短摘要，供检索与提示注入使用。
package main

import (
	"fmt"

	"example.com/go-mini/service"
)

// WorkspaceBrief 保存注入到系统提示词里的工作区摘要，长度受 4096 字节限制。
var WorkspaceBrief = "示例工作区摘要"

func main() {
	fmt.Println(service.Summarize("会话摘要"))
	fmt.Println(GetChangeImpact("service/summary.go"))
}

// GetChangeImpact 根据变更文件返回受影响单元的概览，用于影响面分析。
func GetChangeImpact(path string) string {
	return "impact: " + path
}
