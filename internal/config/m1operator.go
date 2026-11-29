package config

import "fmt"

// THE MODULE 1 OPERATOR KEY (Phase 8, chunk A5; consumer: internal/modops, built by internal/app through modops.FromConfig; Docs/admin-api.md, "Module 1: nodes and dials"). Module 1 has an operator API since
// ADR-0026 (its Docs/operator-api.md): the admin console drains, quarantines and re-audits a verifier node, sets one node's warm-up cap and edits the dials module 1 can reload without a restart, through it. The
// credential is a bearer key whose SHA-256 is the only thing module 1 holds (TM_OPERATOR_KEY_HASHES); this is the key itself. It is a different credential from the callers' keys (PLATFORM_M1_KEY_SECRET derives those)
// and from every other module's operator key.
const (
	VarM1OperatorKey = "PLATFORM_M1_OPERATOR_KEY"

	// The key is what `openssl rand -hex 32` prints (64 characters). Anything shorter than 32 is a password somebody typed, not a key: refused at start-up, naming the variable and never the value. The ceiling is the
	// most one Authorization header value will carry through modclient.
	minM1OperatorKeyBytes = 32
	maxM1OperatorKeyBytes = 200
)

var m1OperatorKeyDoc = fmt.Sprintf("Module 1's operator key, sent as a bearer token on its `/v1/admin/` routes, which the admin console uses to drain, undrain, quarantine, unquarantine and re-audit a verifier node, to set one node's warm-up cap and to list and change module 1's live dials (module 1's `Docs/operator-api.md`). Module 1 holds only the SHA-256 of the key (64 hexadecimal characters), in its own `TM_OPERATOR_KEY_HASHES`: make the key with `openssl rand -hex 32`, give module 1 its hash and the platform the key (`Docs/install.md`). A different credential from the callers' keys (`PLATFORM_M1_KEY_SECRET`) and from every other module's operator key. %d to %d printable ASCII characters with no spaces. The default (unset) means the console's module 1 operator routes answer 503 `module_unconfigured` and the health route says `admin_configured` false for module 1 (the module's anonymous health probes and the read-only node view still work when `PLATFORM_M1_URL` is set); the service still starts. Consumed by `internal/modops.FromConfig`. Never printed or logged.", minM1OperatorKeyBytes, maxM1OperatorKeyBytes)

// validM1OperatorKey judges the key: printable ASCII with no space (it is sent as a bearer token) and of a length that can be a key.
func validM1OperatorKey(raw string) (ok bool, why string) {
	if !validBearerToken(raw) {
		return false, "must be printable ASCII with no spaces (it is sent as a bearer token)"
	}
	if len(raw) < minM1OperatorKeyBytes || len(raw) > maxM1OperatorKeyBytes {
		return false, fmt.Sprintf("must be %d to %d characters (make one with `openssl rand -hex 32`)", minM1OperatorKeyBytes, maxM1OperatorKeyBytes)
	}
	return true, ""
}
