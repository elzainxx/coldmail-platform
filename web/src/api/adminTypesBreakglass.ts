// The shapes of the module 3 credential break-glass (Docs/admin-api.md, "Module 3 credential break-glass"; decisions 14 and 16 of Docs/phase-7-spec.md).

export interface BreakGlassRequest {
  /** module 3's account id, a lower-case uuid */
  account_id: string
  /** 3 to 500 characters */
  reason: string
  /** the account id typed again: the platform refuses unless it equals `account_id` exactly */
  confirm: string
}

/**
 * What the platform answers to a reveal. `smtp_secret` is the mailbox's password: the one thing in this app that must never be kept (it is moved into the holder of
 * pages/admin/breakglass/secretHolder.ts, overwritten here, shown once, and wiped).
 */
export interface BreakGlassReveal {
  account_id: string
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_secret: string
}
