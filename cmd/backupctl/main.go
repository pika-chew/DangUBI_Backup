package main

import (
	"fmt"
	"os"
)

func main() {
	code := run(os.Args[1:], os.Stdout, os.Stderr, newReader)
	if code != 0 {
		fmt.Fprintln(os.Stderr, "조회에 실패했거나 요청이 올바르지 않습니다.")
	}
	os.Exit(code)
}
