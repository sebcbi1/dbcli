package saved

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// show is a name for a message: escaped, at most 64 runes.
func show(name string) string {
	if utf8.RuneCountInString(name) > 64 {
		name = string([]rune(name)[:64]) + "…"
	}
	return output.EscapeText(name)
}

func checkName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf(`invalid name "%s": use letters, digits, _ and - (1 to 64 characters)`, show(name))
	}
	return nil
}

// checkText refuses text with no statement (empty, only comments) or an open string, comment or block.
func checkText(text string, d sqllex.Dialect) error {
	sp := sqllex.NewSplitter(strings.NewReader(text), sqllex.Env{Dialect: d})
	n := 0
	for {
		st, err := sp.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if st.Open {
			return errors.New("unterminated string, comment or block")
		}
		n++
	}
	if n == 0 {
		return errors.New("the query has no statement")
	}
	return nil
}
