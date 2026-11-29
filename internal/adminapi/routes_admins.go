package adminapi

import "net/http"

// adminsRoutes is the group of routes of: the administrators (who they are, making one, issuing a new enrolment code, switching one off). Its handlers are in admins.go; allRoutes lists the group.
var adminsRoutes = []route{
	{http.MethodGet, "/v1/admin/admins", (*API).listAdmins},
	{http.MethodPost, "/v1/admin/admins", (*API).createAdmin},
	{http.MethodPost, "/v1/admin/admins/{id}/enrolment-code", (*API).issueEnrolmentCode},
	{http.MethodPost, "/v1/admin/admins/{id}/deactivate", (*API).deactivateAdmin},
}
