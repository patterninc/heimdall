package status

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/patterninc/heimdall/pkg/object/status"
)

type Status status.Status

const (
	New       Status = 1
	Accepted  Status = 2
	Running   Status = 3
	Failed    Status = 4
	Killed    Status = 5
	Succeeded Status = 6
	Canceling Status = 7
	Canceled  Status = 8
)

const (
	formatErrUnknownStatus = "unknown status: %v"
)

var (
	statusMapping = map[string]status.Status{
		`new`:       status.Status(New),
		`accepted`:  status.Status(Accepted),
		`running`:   status.Status(Running),
		`failed`:    status.Status(Failed),
		`killed`:    status.Status(Killed),
		`succeeded`: status.Status(Succeeded),
		`canceling`: status.Status(Canceling),
		`canceled`:  status.Status(Canceled),
	}
)

func (s *Status) UnmarshalYAML(unmarshal func(interface{}) error) error {

	value, err := status.UnmarshalYaML(unmarshal, statusMapping)

	if err != nil {
		return err
	}

	*s = Status(value)

	return nil

}

func (s *Status) MarshalJSON() ([]byte, error) {

	for k, v := range statusMapping {
		if v == status.Status(*s) {
			return json.Marshal(strings.ToUpper(k))
		}
	}

	return nil, fmt.Errorf(formatErrUnknownStatus, *s)

}

// IsFinal reports whether a job in this status is done for good: nothing will run it or clean it
// up again. Every job that isn't final is on the queue (active_jobs).
func (s Status) IsFinal() bool {
	switch s {
	case Failed, Killed, Succeeded, Canceled:
		return true
	}
	return false
}

// Names lists every status by the name the API uses (`ACTIVE`), sorted.
func Names() []string {
	names := make([]string, 0, len(statusMapping))
	for name := range statusMapping {
		names = append(names, strings.ToUpper(name))
	}
	slices.Sort(names)
	return names
}
