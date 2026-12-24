package server

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// maxReadyRequests is how many requests the line in the briefing names.
const maxReadyRequests = 5

// writeReadyRequests names the requests that only wait to be completed, to an
// account that may complete them. An error costs only this line.
func (a *api) writeReadyRequests(w io.Writer, pa *store.ProjectAccess, project string) {
	if project == "" {
		return
	}
	ids, err := pa.ReadyToComplete(project, time.Now().UTC().Add(-interruptedWindow).Format(time.RFC3339), maxReadyRequests)
	if err != nil || len(ids) == 0 {
		return
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = fmt.Sprintf("REQ-%d", id)
	}
	fmt.Fprintf(w, "Ready to complete (no criterion open, pull request merged): %s. If the work is done: request action=complete request_id=<n>, with evidence.\n", strings.Join(names, ", "))
}
