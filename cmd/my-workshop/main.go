package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/bjornt/my-workshop/internal/cli"
	"github.com/bjornt/my-workshop/internal/workshop"
)

func main() {
	log := workshop.DefaultLogger
	if err := cli.Run(os.Args[1:], nil, log); err != nil {
		var exit *cli.ExitError
		if errors.As(err, &exit) {
			if exit.Err != nil {
				fmt.Fprintln(os.Stderr, exit.Err)
			}
			os.Exit(exit.Code)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
