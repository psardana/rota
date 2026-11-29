package gate

import (
	"fmt"
	"testing"
	"time"

	"github.com/psardana/rota/internal/model"
)

func BenchmarkPlan40Jobs(b *testing.B) {
	var jobs []model.Job
	for i := 1; i <= 40; i++ {
		j := job(int64(i), fmt.Sprint("j", i), model.Priority(i%4), float64(1+i%4), 30+i*3)
		if i%3 == 0 {
			j.Triggers = []model.Trigger{{Kind: model.TriggerCron, Cron: fmt.Sprintf("%d %d * * *", i%60, i%24)}}
		}
		if i%5 == 0 {
			j.Triggers = append(j.Triggers, model.Trigger{Kind: model.TriggerWindow, From: "22:00", To: "06:00"})
		}
		jobs = append(jobs, j)
	}
	blocks := []model.Block{{ID: 1, Start: t0.Add(time.Hour), End: t0.Add(3 * time.Hour), Weekly: true}}
	for i := 0; i < b.N; i++ {
		Plan(State{Now: t0, Jobs: jobs, Blocks: blocks, Machine: machine(), Settings: settings()})
	}
}
