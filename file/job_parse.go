package file

import (
	"fmt"
	"time"

	"github.com/taybart/rest/server"
)

// parseJobs checks the server's jobs, and sets their Interval and Limit
func parseJobs(jobs []*server.Job) error {
	names := make(map[string]bool, len(jobs))
	for _, job := range jobs {
		if names[job.Name] {
			return fmt.Errorf("duplicate job %q", job.Name)
		}
		names[job.Name] = true

		var err error
		if job.Interval, err = jobDuration(job, "every", job.Every); err != nil {
			return err
		}
		if job.Limit, err = jobDuration(job, "timeout", job.Timeout); err != nil {
			return err
		}
		if job.Limit == 0 {
			job.Limit = job.Interval
		}
	}
	return nil
}

func jobDuration(job *server.Job, attr, val string) (time.Duration, error) {
	if val == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(val)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("job %q: %s must be a duration (ex. \"1m\"), got %q", job.Name, attr, val)
	}
	return d, nil
}
