// The panic switch and the kill switches of the admin API (Docs/admin-api.md), one typed function per route. Every route needs an administrator on aal2; the platform judges each call again.
// A change asks for the administrator's reason, which the platform writes to the audit log in the same transaction as the change.
import { api, type RequestOptions } from './client.ts'
import type { SwitchChanged, SwitchesView } from './adminTypesSwitches.ts'

type Opts = Pick<RequestOptions, 'signal'>

const enc = encodeURIComponent

export const adminSwitchesApi = {
  /** The truth of the moment: the four switches and, for each module, whether it is halted and whether the module has been seen halted. Cheap: it is polled. */
  get: (o: Opts = {}) => api.get<SwitchesView>('/v1/admin/switches', o),
  /** Engage a switch (a repeat is `409 conflict`, reason `already_engaged`). */
  engage: (name: string, reason: string, o: Opts = {}) => api.post<SwitchChanged>(`/v1/admin/switches/${enc(name)}/engage`, { reason }, o),
  /** Release a switch (a switch that is off is `409 conflict`, reason `not_engaged`). */
  release: (name: string, reason: string, o: Opts = {}) => api.post<SwitchChanged>(`/v1/admin/switches/${enc(name)}/release`, { reason }, o),
}
