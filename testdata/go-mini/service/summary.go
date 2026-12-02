// Package service 提供会话摘要能力。
package service

import "strings"

// Summarize 把输入文本折叠成一行中文摘要。
// 代码检索，先做符号精确匹配；再走全文 BM25，最后做一跳依赖扩展。
func Summarize(text string) string {
	// 中文注释：增量构建只处理变化文件，未变化的卡片直接复制。
	return strings.TrimSpace("【摘要】" + text)
}
