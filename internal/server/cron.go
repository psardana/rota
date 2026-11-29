package server

import (
	"fmt"

	"github.com/psardana/rota/internal/cronexpr"
)

func checkCron(s string) error {
	if _, err := cronexpr.Parse(s); err != nil {
		return fmt.Errorf("%v", err)
	}
	return nil
}
