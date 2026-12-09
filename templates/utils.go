package templates

import (
	"bytes"
	"strings"
	"text/template"
)

// escapeParamString escapes a value for XML text content.
// Line breaks are encoded as character references so values are passed exactly
// (XML parsers normalize literal CR/CRLF in text content).
func escapeParamString(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\r", "&#xD;")
	s = strings.ReplaceAll(s, "\n", "&#xA;")
	return s
}

// compactTemplate removes line breaks and indentation of a template source
func compactTemplate(s string) string {
	var result strings.Builder
	for line := range strings.SplitSeq(s, "\n") {
		if l := strings.TrimSpace(line); len(l) > 0 {
			result.WriteString(l)
		}
	}
	return result.String()
}

// render compacts template source before substitution, so values
// (credentials, tokens) are never altered by the compaction
func render(name, src string, data any) (string, error) {
	t, err := template.New(name).Parse(compactTemplate(src))
	if err != nil {
		return "", err
	}
	var tpl bytes.Buffer
	if err := t.Execute(&tpl, data); err != nil {
		return "", err
	}
	return tpl.String(), nil
}
