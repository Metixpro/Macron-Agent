package textutil

import (
	"regexp"
	"strings"
)

var (
	noteOpenRe        = regexp.MustCompile(`(?i)<(work_notes|files_sent)\b[^>]*>`)
	noteCloseRe       = regexp.MustCompile(`(?i)</(work_notes|files_sent)\b[^>]*>`)
	partialOpenNoteRe = regexp.MustCompile(`(?is)<(?:work_notes|files_sent)\b[^>]*\z`)
	codeSpanRe        = regexp.MustCompile("(?s)```.*?(?:```|\\z)|~~~.*?(?:~~~|\\z)|`[^`\n]*`")
	blankLinesRe      = regexp.MustCompile(`\n{3,}`)
)

// StripInternalNotes removes internal agent bookkeeping tags (<work_notes>, <files_sent>)
// emitted outside code blocks, including truncated trailing opening tags during streaming.
// A note is removed together with everything inside it, code spans included; tags that
// only appear inside code are kept.
func StripInternalNotes(s string) string {
	if !strings.Contains(s, "<") {
		return strings.TrimSpace(s)
	}
	lower := strings.ToLower(s)
	if !strings.Contains(lower, "work_notes") && !strings.Contains(lower, "files_sent") {
		return strings.TrimSpace(s)
	}
	var b strings.Builder
	open := "" // name of the note whose body is being dropped
	prose := func(part string) {
		for part != "" {
			if open != "" {
				end := noteEnd(part, open)
				if end < 0 {
					return
				}
				part, open = part[end:], ""
				continue
			}
			loc := noteOpenRe.FindStringSubmatchIndex(part)
			if loc == nil {
				part = noteCloseRe.ReplaceAllString(part, "")
				b.WriteString(partialOpenNoteRe.ReplaceAllString(part, ""))
				return
			}
			b.WriteString(noteCloseRe.ReplaceAllString(part[:loc[0]], ""))
			open = part[loc[2]:loc[3]]
			part = part[loc[1]:]
		}
	}
	last := 0
	for _, loc := range codeSpanRe.FindAllStringIndex(s, -1) {
		prose(s[last:loc[0]])
		if open == "" {
			b.WriteString(s[loc[0]:loc[1]])
		}
		last = loc[1]
	}
	prose(s[last:])
	return strings.TrimSpace(blankLinesRe.ReplaceAllString(b.String(), "\n\n"))
}

// noteEnd returns the offset just past the first closing tag for the named note, or -1.
func noteEnd(part, name string) int {
	for _, loc := range noteCloseRe.FindAllStringSubmatchIndex(part, -1) {
		if strings.EqualFold(part[loc[2]:loc[3]], name) {
			return loc[1]
		}
	}
	return -1
}
