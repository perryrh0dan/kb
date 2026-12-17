package confluence

import (
	"strings"

	"golang.org/x/net/html"
)

// Convert Confluence storage markup into Markdown without flattening preformatted text.
func stripHTML(raw string) string {
	for {
		before, rest, ok := strings.Cut(raw, "<![CDATA[")
		if !ok {
			break
		}
		value, after, ok := strings.Cut(rest, "]]>")
		if !ok {
			break
		}
		raw = before + html.EscapeString(value) + after
	}
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, pre bool) {
		if n.Type == html.TextNode {
			if pre {
				b.WriteString(n.Data)
			} else {
				b.WriteString(strings.ReplaceAll(n.Data, "\n", " "))
			}
			return
		}
		if n.Type != html.ElementNode && n.Type != html.DocumentNode {
			return
		}
		attr := func(key string) string {
			for _, a := range n.Attr {
				if a.Key == key {
					return a.Val
				}
			}
			return ""
		}
		begin, end := "", ""
		switch n.Data {
		case "script", "style", "head":
			return
		case "h1", "h2", "h3", "h4", "h5", "h6":
			begin = "\n\n" + strings.Repeat("#", int(n.Data[1]-'0')) + " "
			end = "\n"
		case "p", "div", "br", "ul", "ol", "table":
			if n.Parent.Data != "td" && n.Parent.Data != "th" && n.Parent.Data != "li" {
				end = "\n"
			}
		case "li":
			begin = "\n- "
		case "pre", "ac:plain-text-body":
			begin = "\n```\n"
			end = "\n```\n"
			pre = true
		case "code":
			if !pre {
				begin = "`"
				end = "`"
			}
		case "tr":
			begin = "\n|"
			var cols int
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				if child.Data == "th" {
					cols++
				}
			}
			if cols > 0 {
				end = "\n|" + strings.Repeat(" --- |", cols)
			}
		case "th", "td":
			begin = " "
			end = " |"
		case "a":
			if url := attr("href"); url != "" {
				begin = "["
				end = "](" + url + ")"
			}
		case "ri:page":
			begin = attr("ri:content-title")
		case "ri:attachment":
			begin = attr("ri:filename")
		case "img":
			begin = attr("alt")
		case "ac:structured-macro":
			begin = "\n[" + attr("ac:name") + "] "
			end = "\n"
		case "ac:parameter":
			end = "\n"
		}
		b.WriteString(begin)
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, pre)
		}
		b.WriteString(end)
	}
	walk(root, false)
	return strings.TrimSpace(b.String())
}
