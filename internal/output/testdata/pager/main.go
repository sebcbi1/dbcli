// Command pager is a test pager: "cat" copies stdin to stdout, "quit" reads
// one byte and exits like a user pressing q.
package main

import (
	"io"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "quit" {
		os.Stdin.Read(make([]byte, 1))
		return
	}
	io.Copy(os.Stdout, os.Stdin)
}
