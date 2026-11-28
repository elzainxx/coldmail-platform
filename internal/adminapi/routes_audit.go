package adminapi

import "net/http"

// auditRoutes is the group of routes of: the audit log. Its rows and handlers live in this file (and files named *.go); allRoutes lists the group. Both are reads: nothing here writes the log.
var auditRoutes = []route{
	{http.MethodGet, "/v1/admin/audit", (*API).searchAudit},
	{http.MethodGet, "/v1/admin/audit.csv", (*API).auditCSV},
}
