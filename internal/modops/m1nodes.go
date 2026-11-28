// m1nodes.go: what the admin console says about module 1 (Phase 7, chunk C8, module 1 part). It holds words and one constant answer, and imports nothing.
//
// MODULE 1 HAS NO OPERATOR API. Its nodes, their promotion (a green audit), their quarantine (the health watcher) and their warm-up are automatic inside its control plane, and its dials are environment
// variables read once at boot. So, unlike modules 2 and 3 (which this package drives over their admin API), module 1 is shown READ-ONLY and the screen says why. The nodes themselves are read from the
// database by the admin store (internal/admin/m1nodes.go: the install function platform.m1_nodes(), db/install/postmodule1.sql, Docs/install.md step 3b); this file keeps the sentences, so that the answer, the
// document and the screen's copy say the same thing, and the dial list, which is a constant: there is nothing to list.
//
// It imports no other package of the platform on purpose: the admin store and this package are built by different slices at the same time and must not be able to break each other's build.

package modops

// The notes the console shows beside module 1's screens. One wording each.
const (
	// M1Note is on the node view: what the screen cannot do, and why.
	M1Note = "module 1 has no operator API: node actions and dial changes are configuration and restart operations"
	// M1ConfigNote is on the dial list: module 1's dials are read once at boot and no API reads them back.
	M1ConfigNote = "module 1 has no operator API: its dials are environment variables read at boot, so there is nothing to list or edit here; a change is an environment edit and a restart"
)

// M1ConfigView is the answer of GET /v1/admin/modules/m1/config: an honest empty list that says why it is empty and that nothing is editable.
type M1ConfigView struct {
	Items    []struct{} `json:"items"`
	Editable bool       `json:"editable"`
	Note     string     `json:"note"`
}

// NewM1ConfigView is the (constant) answer for module 1's dials. The list is empty, never null.
func NewM1ConfigView() M1ConfigView {
	return M1ConfigView{Items: []struct{}{}, Editable: false, Note: M1ConfigNote}
}
