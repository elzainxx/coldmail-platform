// m1nodes.go: the sentence of the legacy read-only node view of module 1 (Phase 7, chunk C8, module 1 part; superseded in Phase 8, chunk A5, by module 1's operator API, m1ops.go). It holds one constant and
// imports nothing.
//
// WHAT IT IS NOW. Module 1 gained an operator API (ADR-0026), and the console's node list is that API's (`GET /v1/admin/modules/m1/nodes`). The Phase 7 view stays, additively, for the one case the operator API
// cannot serve: a platform that holds no module 1 operator key (or a module 1 that holds no operator key hash) can still READ module 1's nodes, from the database, through the install function
// platform.m1_nodes() (internal/admin/m1nodes.go; db/install/postmodule1.sql; Docs/install.md step 3b). The route asks for it with `?source=database`, and it answers what it always answered, `editable: false`
// and this note.
//
// It imports no other package of the platform on purpose: the admin store and this package are built by different slices at the same time and must not be able to break each other's build.

package modops

// M1Note is on the database view of the nodes: what that view is and where the actions are.
const M1Note = "this is the read-only database view of module 1's nodes; the node actions and the dials are module 1's operator API, which is this route without the source parameter and needs the platform's operator key for module 1"
