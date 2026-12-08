package main

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/psardana/rota/internal/enforce"
	"github.com/psardana/rota/internal/model"
	"github.com/psardana/rota/internal/server"
)

// agentEnv carries the process that started rota mcp to the commands it runs.
const agentEnv = "ROTA_AGENT_PID"

func pidFlag(fs *flag.FlagSet) *string {
	return fs.String("pid", "", "the process that does the work, e.g. $$ in a script; the job ends when it does")
}

// caller says which process is behind this command. Without --pid that is
// the agent the command runs under, if there is one Rota knows. The shell
// that ran it is no use: agents start a new one for every command.
func caller(pid string) (server.Caller, error) {
	if pid != "" {
		n, err := strconv.Atoi(pid)
		if err != nil || n <= 1 {
			return server.Caller{}, fmt.Errorf("--pid %q: give a process id", pid)
		}
		return server.Caller{PID: n}, nil
	}
	var by server.Caller
	if ps, err := enforce.ReadProcs(); err == nil {
		agents := slices.DeleteFunc(slices.Clone(model.Tools), func(t string) bool { return t == "script" })
		by.AgentPID = enforce.AgentPID(ps, os.Getppid(), agents...)
	}
	if by.AgentPID == 0 {
		by.AgentPID, _ = strconv.Atoi(os.Getenv(agentEnv))
	}
	return by, nil
}
