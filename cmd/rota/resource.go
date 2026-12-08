package main

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/psardana/rota/internal/server"
)

func sayResource(r server.Resource) string {
	s := fmt.Sprintf("%s: %d of %d in use", r.Name, len(r.Holders), r.Capacity)
	if len(r.Holders) > 0 {
		s += " (" + strings.Join(r.Holders, ", ") + ")"
	}
	if r.Waiting > 0 {
		s += fmt.Sprintf(", %d waiting", r.Waiting)
	}
	return s
}

func cmdResource(args []string) int {
	if len(args) == 0 {
		args = []string{"ls"}
	}
	switch args[0] {
	case "ls", "list":
		s, err := snapshot()
		if err != nil {
			return die(err)
		}
		if len(s.Named) == 0 {
			fmt.Println("No named resources yet. A job takes one with --needs NAME; it holds one job at a time unless you set more.")
		}
		for _, r := range s.Named {
			fmt.Println(sayResource(r))
		}
		return 0
	case "set":
		if len(args) != 3 {
			return dieUsage(errors.New("use: rota resource set NAME CAPACITY"))
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 1 {
			return dieUsage(fmt.Errorf("capacity %q: use a number from 1", args[2]))
		}
		if err := call("PUT", "/api/resources/"+url.PathEscape(args[1]), map[string]int{"capacity": n}, nil); err != nil {
			return die(err)
		}
		fmt.Printf("%s: up to %d at a time\n", strings.ToLower(args[1]), n)
		return 0
	case "rm", "remove":
		if len(args) != 2 {
			return dieUsage(errors.New("use: rota resource rm NAME"))
		}
		if err := call("DELETE", "/api/resources/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return die(err)
		}
		fmt.Printf("%s: back to one at a time\n", strings.ToLower(args[1]))
		return 0
	}
	return dieUsage(fmt.Errorf("unknown resource command %q", args[0]))
}
