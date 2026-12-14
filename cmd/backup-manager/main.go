package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--coordinate" {
		if err := coordinate(os.Args[2:], os.Stdout); err != nil {
			fail(err)
		}
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "--simulate" {
		fmt.Fprintln(os.Stderr, "사용법: --simulate 또는 --coordinate --settings <파일>. 자동 백업은 실행하지 않습니다.")
		os.Exit(2)
	}
	if err := simulate(os.Stdout); err != nil {
		fail(err)
	}
}
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
