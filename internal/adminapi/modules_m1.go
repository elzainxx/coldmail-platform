package adminapi

// modules_m1.go: the handlers of module 1's read-only view (chunk C8, agent G4b; the rows are routes_modules_m1.go, the reference is Docs/admin-api.md).
//
// MODULE 1 HAS NO OPERATOR API. Its nodes, their promotion, quarantine and warm-up are automatic inside its control plane and its dials are environment variables read at boot. The console therefore shows module 1
// READ-ONLY, through the database: the nodes come from platform.m1_nodes() (an install function, db/install/postmodule1.sql, Docs/install.md step 3b, read by internal/admin/m1nodes.go), and the screen says what it
// cannot do (`editable: false` and a note, the words of internal/modops/m1nodes.go). There is no POST here and there will be none until module 1 grows an operator API.
//
// NOT AUDITED: the view is operator metadata about the platform's own machines, not a user's content (decision 11). The admin check is the store's, inside its transaction; the middleware has already judged the token.

import (
	"context"
	"errors"
	"net/http"

	"github.com/coldmail-platform/platform/internal/admin"
	"github.com/coldmail-platform/platform/internal/modops"
)

// M1NodeSource is what the nodes handler asks of the store. *admin.Store satisfies it; the tests of this package give a fake, so that the HTTP layer (the shape, the closed errors) is tested without a database.
type M1NodeSource interface {
	M1Nodes(ctx context.Context, adminID string) ([]admin.M1Node, error)
}

var _ M1NodeSource = (*admin.Store)(nil)

func (a *API) m1src() M1NodeSource {
	if a.deps.M1Nodes != nil {
		return a.deps.M1Nodes
	}
	return a.store
}

func init() { registerMapper(mapM1Nodes) }

// mapM1Nodes: the install function is not there (step 3b was not run): 503 `module_unconfigured`, naming the module in `details.module` and nothing else.
func mapM1Nodes(err error) (Mapped, bool) {
	if errors.Is(err, admin.ErrM1NodesUnavailable) {
		return Mapped{Code: codeModuleUnconfig, Details: []any{"module", "m1"}}, true
	}
	return Mapped{}, false
}

// m1NodesView is the answer of GET /v1/admin/modules/m1/nodes.
type m1NodesView struct {
	Nodes []admin.M1Node `json:"nodes"`
	// Quarantined lists the ids of the nodes whose status is quarantined or recovering, in the order of Nodes: module 1's quarantine list. Module 1 records neither when nor why a node was quarantined; the node's
	// last_audit is the evidence the tables hold.
	Quarantined []string `json:"quarantined"`
	// Editable is always false: module 1 offers no operator API to edit anything with.
	Editable bool   `json:"editable"`
	Note     string `json:"note"`
}

// newM1NodesView builds the answer from the rows: the quarantine list is derived from them, and neither list is ever null.
func newM1NodesView(nodes []admin.M1Node) m1NodesView {
	if nodes == nil {
		nodes = []admin.M1Node{}
	}
	return m1NodesView{Nodes: nodes, Quarantined: m1Quarantined(nodes), Editable: false, Note: modops.M1Note}
}

// m1Quarantined is the ids of the nodes that are quarantined or recovering (a quarantined node earning its way back through a canary is still not a general candidate), never nil.
func m1Quarantined(nodes []admin.M1Node) []string {
	out := []string{}
	for _, n := range nodes {
		if n.Status == admin.M1StatusQuarantined || n.Status == admin.M1StatusRecovering {
			out = append(out, n.ID)
		}
	}
	return out
}

// m1Nodes answers GET /v1/admin/modules/m1/nodes: the nodes, the quarantine list derived from them, `editable: false` and the note.
func (a *API) m1Nodes(w http.ResponseWriter, r *http.Request, p principal) {
	nodes, err := a.m1src().M1Nodes(r.Context(), p.AdminID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newM1NodesView(nodes))
}

// m1Config answers GET /v1/admin/modules/m1/config: module 1's dials are environment variables read at boot and no API reads them back, so the honest answer is an empty list that says why.
func (a *API) m1Config(w http.ResponseWriter, _ *http.Request, _ principal) {
	writeJSON(w, http.StatusOK, modops.NewM1ConfigView())
}
