package textutil

import "testing"

func TestStripInternalNotesDropsCodeInsideNotes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "edit_note_with_template_literals",
			in:   "Updated the greeting.\n\n<work_notes>\nFiles changed: app.js\nedited app.js: «`Hi ${name}`» → «`Hello ${name}`»\n</work_notes>",
			want: "Updated the greeting.",
		},
		{
			name: "command_note_with_inline_code",
			in:   "Built it.\n\n<work_notes>\n$ echo `git rev-parse HEAD` → exit 0: 25fdc7e\n</work_notes>\n",
			want: "Built it.",
		},
		{
			name: "fenced_block_inside_note",
			in:   "Done.\n<work_notes>\n```\nnot for the user\n```\n</work_notes>\nAfter the note.",
			want: "Done.\n\nAfter the note.",
		},
		{
			name: "unclosed_streaming_note_with_inline_code",
			in:   "Done.\n<work_notes>\n$ go test `go list ./...`",
			want: "Done.",
		},
		{
			name: "files_sent_with_code_after_it",
			in:   "<files_sent>report.pdf</files_sent>\nRun `make report` to rebuild it.",
			want: "Run `make report` to rebuild it.",
		},
		{
			name: "tags_inside_code_are_kept",
			in:   "Tag `<work_notes>` is internal.\n```xml\n<files_sent>a.txt</files_sent>\n```\n<work_notes>`secret`</work_notes>",
			want: "Tag `<work_notes>` is internal.\n```xml\n<files_sent>a.txt</files_sent>\n```",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripInternalNotes(tc.in); got != tc.want {
				t.Fatalf("StripInternalNotes(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
