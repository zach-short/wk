package board

import (
	"slices"
	"testing"
)

const escapedPipeHeader = "Files it owns"

const escapedPipeTableHead = "| # | Task | Files it owns |\n|---|---|---|\n"

func escapedPipeErrorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func requireEscapedPipeResult(t *testing.T, call, got string, err error, want, wantErr string) {
	t.Helper()
	if got != want || escapedPipeErrorText(err) != wantErr {
		t.Errorf("%s = %q, error %q; want %q, error %q", call, got, escapedPipeErrorText(err), want, wantErr)
	}
}

func TestEscapedPipeStaysInsideItsCell(t *testing.T) {
	tests := []struct {
		name, line, row, cell, column string
	}{
		{"code span in an earlier cell", "| 7 | Support `a \\| b` output | `cmd/a.go` |", "7", "`cmd/a.go`", "`cmd/a.go`"},
		{"code span in the final cell", "| 8 | x | `docs/a\\|b.md` |", "8", "`docs/a|b.md`", "`docs/a|b.md`"},
		{"outside a code span", `| 9 | a \| b | c \| d |`, "9", "c | d", "c | d"},
		{"several in one cell", `| 9 | x | a\|b\|\|c |`, "9", "a|b||c", "a|b||c"},
		{"start of a cell", `| 9 | x |\| a |`, "9", "| a", "| a"},
		{"row number", `| 9\|1 | x | a |`, "9|1", "a", "a"},
		{"one backslash", `| 9 | x | a\|b |`, "9", "a|b", "a|b"},
		{"two backslashes", `| 9 | x | a\\|b |`, "9", "b", `a\\`},
		{"three backslashes", `| 9 | x | a\\\|b |`, "9", `a\\|b`, `a\\|b`},
		{"four backslashes", `| 9 | x | a\\\\|b |`, "9", "b", `a\\\\`},
		{"two backslashes before the closing border", `| 9 | x | a\\|`, "9", `a\\`, `a\\`},
		{"three backslashes at the end of the line", `| 9 | x | a\\\|`, "9", `a\\|`, `a\\|`},
		{"backslashes away from a pipe", `| 9 | x | a\b\\c\ |`, "9", `a\b\\c\`, `a\b\\c\`},
		{"trailing escaped pipe", `| 9 | x | a \|`, "9", "a |", "a |"},
		{"trailing escaped pipe before spaces", "| 9 | x | a \\| \t\r", "9", "a |", "a |"},
		{"trailing escaped pipe then a border", `| 9 | x | a \||`, "9", "a |", "a |"},
		{"no closing border", `| 9 | a \| b | c \| d`, "9", "c | d", "c | d"},
		{"empty final cell", `| 9 | a \| b | |`, "9", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := escapedPipeTableHead + tt.line + "\n"
			cell, err := Cell(text, tt.row)
			requireEscapedPipeResult(t, "Cell", cell, err, tt.cell, "")
			column, err := Column(text, tt.row, escapedPipeHeader)
			requireEscapedPipeResult(t, "Column", column, err, tt.column, "")
		})
	}
}

func TestEscapedPipeDoesNotCountAsACell(t *testing.T) {
	text := escapedPipeTableHead + `| 9 \| 1 |` + "\n" + `| 7 | a \| b |` + "\n"
	cell, err := Cell(text, "9 | 1")
	requireEscapedPipeResult(t, "Cell", cell, err, "", `board row "9 | 1" has 1 cell, want at least 2`)
	column, err := Column(text, "7", escapedPipeHeader)
	requireEscapedPipeResult(t, "Column", column, err, "", `board row "7" has no "Files it owns" column`)
}

func TestEscapedPipeInHeader(t *testing.T) {
	tests := []struct {
		name, head, header, want, wantErr string
	}{
		{"before the wanted column", `| # | In \| out | Files it owns |`, escapedPipeHeader, "`cmd/a.go`", ""},
		{"in the wanted column", `| # | Task | Files \| dirs |`, "Files | dirs", "`cmd/a.go`", ""},
		{"at the end with no border", `| # | Task | Files \|`, "Files |", "`cmd/a.go`", ""},
		{"even backslashes separate", `| # \\| Task | Files it owns |`, escapedPipeHeader, "`cmd/a.go`", ""},
		{"part of a header does not match", `| # | Task | Files \| dirs |`, "dirs", "", `board row "7" has no "dirs" column`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := tt.head + "\n|---|---|---|\n| 7 | x | `cmd/a.go` | z |\n"
			got, err := Column(text, "7", tt.header)
			requireEscapedPipeResult(t, "Column", got, err, tt.want, tt.wantErr)
		})
	}
}

func TestEscapedPipeColumnThenParse(t *testing.T) {
	tests := []struct {
		name, line, row string
		paths           []string
	}{
		{"pipe in the task", "| 7 | Support `a \\| b` output | `cmd/a.go` |", "7", []string{"cmd/a.go"}},
		{"pipe in the path", "| 8 | x | `docs/a\\|b.md` |", "8", []string{"docs/a|b.md"}},
		{"pipes in both with no border", "| 9 | `a \\| b` | `docs/a\\|b.md`, `cmd/`", "9", []string{"docs/a|b.md", "cmd/"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cell, err := Column(escapedPipeTableHead+tt.line, tt.row, escapedPipeHeader)
			if err != nil {
				t.Fatal(err)
			}
			paths, unread := Parse(cell)
			if !slices.Equal(paths, tt.paths) || len(unread) != 0 {
				t.Errorf("Parse(%q) = %q, %q; want %q and nothing unread", cell, paths, unread, tt.paths)
			}
		})
	}
}

func TestRowsWithoutBackslashKeepTheirResults(t *testing.T) {
	const (
		noRow    = `board has no table row "7"`
		oneCell  = `board row "7" has 1 cell, want at least 2`
		noColumn = `board row "7" has no "Files it owns" column`
	)
	tests := []struct {
		name, line, cell, cellErr, column, columnErr string
	}{
		{"full row", "| 7 | x | `cmd/a.go` |", "`cmd/a.go`", "", "`cmd/a.go`", ""},
		{"no closing border", "| 7 | x | `cmd/a.go`", "`cmd/a.go`", "", "`cmd/a.go`", ""},
		{"no padding", "|7|x|a|", "a", "", "a", ""},
		{"indented with a carriage return", " \t| 7 | x | a | \r", "a", "", "a", ""},
		{"empty middle cell", "| 7 || a |", "a", "", "a", ""},
		{"blank final cell", "| 7 | x | |", "", "", "", ""},
		{"empty final cell", "| 7 | x ||", "", "", "", ""},
		{"missing final cell", "| 7 | x |", "x", "", "", noColumn},
		{"missing final cell and border", "| 7 | x", "x", "", "", noColumn},
		{"extra cell", "| 7 | x | a | b |", "b", "", "a", ""},
		{"double closing border", "| 7 | x | a ||", "", "", "a", ""},
		{"pipe in a code span", "| 7 | `a | b` | c |", "c", "", "b`", ""},
		{"non-ASCII text", "| 7 | é | docs/ü.md |", "docs/ü.md", "", "docs/ü.md", ""},
		{"only the row number", "| 7 |", "", oneCell, "", noColumn},
		{"only the row number and no border", "| 7", "", oneCell, "", noColumn},
		{"longer row number", "| 77 | x | a |", "", noRow, "", noRow},
		{"decorated row number", "| #7 | x | a |", "", noRow, "", noRow},
		{"empty first cell", "|| 7 | a |", "", noRow, "", noRow},
		{"lone border", "|", "", noRow, "", noRow},
		{"two borders", "||", "", noRow, "", noRow},
		{"no opening border", "7 | x | a |", "", noRow, "", noRow},
		{"empty line", "", "", noRow, "", noRow},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := escapedPipeTableHead + tt.line + "\n"
			cell, err := Cell(text, "7")
			requireEscapedPipeResult(t, "Cell", cell, err, tt.cell, tt.cellErr)
			column, err := Column(text, "7", escapedPipeHeader)
			requireEscapedPipeResult(t, "Column", column, err, tt.column, tt.columnErr)
		})
	}
}
