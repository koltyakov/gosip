package templates

import (
	"strings"
)

func escapeParamString(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

func compactTemplate(s string) string {
	var result string
	for line := range strings.SplitSeq(s, "\n") {
		if l := strings.TrimSpace(line); len(l) > 0 {
			result += l
		}
	}
	return result
}
