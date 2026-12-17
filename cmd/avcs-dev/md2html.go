package main

import (
	"fmt"
	"html"
	"os"
	"regexp"
	"strings"
)

// The guides of docs/user are printed to PDF for the distribution (07 §7). This
// converter knows the part of Markdown that they use: headings, paragraphs,
// flat lists, tables, fenced code, bold, inline code and links.

var (
	mdCode    = regexp.MustCompile("`([^`]+)`")
	mdBold    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdLink    = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	mdOrdered = regexp.MustCompile(`^\d+\. `)
	mdRule    = regexp.MustCompile(`^\|[\s:|-]+\|$`)
)

const htmlHead = `<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>%s</title><style>
body{font:11pt/1.45 "Segoe UI",sans-serif;margin:0;color:#111}
h1{font-size:20pt}h2{font-size:14pt;margin-top:1.4em}h3{font-size:12pt}
h1,h2,h3{break-after:avoid}
code,pre{font-family:Consolas,monospace;font-size:9.5pt}
pre{background:#f3f3f3;padding:8px;white-space:pre-wrap;overflow-wrap:anywhere}
table{border-collapse:collapse;width:100%%}td,th{border:1px solid #bbb;padding:3px 6px;text-align:left;vertical-align:top}
tr{break-inside:avoid}
</style></head><body>
`

// inline renders the marks inside a line; the content of code is left as it is.
func inline(s string) string {
	var codes []string
	s = mdCode.ReplaceAllStringFunc(s, func(m string) string {
		codes = append(codes, "<code>"+html.EscapeString(m[1:len(m)-1])+"</code>")
		return fmt.Sprintf("\x00%d\x00", len(codes)-1)
	})
	s = html.EscapeString(s)
	s = mdBold.ReplaceAllString(s, "<strong>$1</strong>")
	s = mdLink.ReplaceAllString(s, `<a href="$2">$1</a>`)
	for i, code := range codes {
		s = strings.Replace(s, fmt.Sprintf("\x00%d\x00", i), code, 1)
	}
	return s
}

func cells(line string) []string {
	parts := strings.Split(strings.Trim(line, "|"), "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// markdownToHTML renders a whole document; title is that of the page.
func markdownToHTML(source, title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, htmlHead, html.EscapeString(title))
	open := "" // the element that the next lines may continue
	closeOpen := func() {
		if open != "" {
			b.WriteString("</" + open + ">\n")
			open = ""
		}
	}
	start := func(element string) bool {
		if open == element {
			return false
		}
		closeOpen()
		open = element
		b.WriteString("<" + element + ">\n")
		return true
	}
	fenced := false
	for _, line := range strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n") {
		text := strings.TrimSpace(line)
		if strings.HasPrefix(text, "```") {
			if fenced {
				b.WriteString("</pre>\n")
			} else {
				closeOpen()
				b.WriteString("<pre>")
			}
			fenced = !fenced
			continue
		}
		if fenced {
			b.WriteString(html.EscapeString(line) + "\n")
			continue
		}
		switch {
		case text == "":
			closeOpen()
		case strings.HasPrefix(text, "#"):
			closeOpen()
			level := len(text) - len(strings.TrimLeft(text, "#"))
			fmt.Fprintf(&b, "<h%d>%s</h%d>\n", level, inline(strings.TrimSpace(text[level:])), level)
		case strings.HasPrefix(text, "- "):
			start("ul")
			b.WriteString("<li>" + inline(text[2:]) + "</li>\n")
		case mdOrdered.MatchString(text):
			// A list that a code block has interrupted keeps its numbers.
			number, rest, _ := strings.Cut(text, ". ")
			start("ol")
			fmt.Fprintf(&b, "<li value=\"%s\">%s</li>\n", number, inline(rest))
		case strings.HasPrefix(text, "|"):
			if mdRule.MatchString(text) {
				continue
			}
			tag := "td"
			if start("table") {
				tag = "th"
			}
			b.WriteString("<tr>")
			for _, cell := range cells(text) {
				fmt.Fprintf(&b, "<%s>%s</%s>", tag, inline(cell), tag)
			}
			b.WriteString("</tr>\n")
		default:
			if !start("p") {
				b.WriteString("\n")
			}
			b.WriteString(inline(text))
		}
	}
	closeOpen()
	if fenced {
		b.WriteString("</pre>\n")
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// md2htmlCmd is md2html --in guide.md --out guide.html.
func md2htmlCmd(args []string, e env) error {
	in, out, err := inOut(args, e)
	if err != nil {
		return err
	}
	source, err := os.ReadFile(in) //nolint:gosec // G304: the file the developer named
	if err != nil {
		return err
	}
	title := strings.TrimSpace(strings.TrimLeft(strings.SplitN(string(source), "\n", 2)[0], "# "))
	return os.WriteFile(out, []byte(markdownToHTML(string(source), title)), 0o600) //nolint:gosec // G703: the file the developer named
}
