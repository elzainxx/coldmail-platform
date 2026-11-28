package adminapi

import "net/http"

// monitorRoutes is the group of routes of: monitoring, a job's items and content, acting for a user. Its rows and handlers live in this file (and files named *.go); allRoutes lists the group.
var monitorRoutes = []route{
	{http.MethodGet, "/v1/admin/jobs", (*API).listJobs},
	{http.MethodGet, "/v1/admin/jobs/{id}", (*API).getJob},
	{http.MethodGet, "/v1/admin/jobs/{id}/items", (*API).jobItems},
	{http.MethodGet, "/v1/admin/jobs/{id}/content", (*API).jobContent},
	{http.MethodGet, "/v1/admin/jobs/{id}/items/{ordinal}/message", (*API).jobMessage},
	{http.MethodPost, "/v1/admin/jobs/{id}/cancel", (*API).cancelJob},
	{http.MethodPost, "/v1/admin/jobs/{id}/pause", (*API).pauseJob},
	{http.MethodPost, "/v1/admin/jobs/{id}/resume", (*API).resumeJob},
}
