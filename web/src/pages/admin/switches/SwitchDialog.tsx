// The dialog that engages or releases ONE switch. A reason of 3 to 500 characters is asked for either way (ReasonDialog: the platform writes it to the audit log in the same transaction as the
// change); ENGAGING also asks for the word PANIC typed out, for the panic switch and for every kill switch, so that a switch is never thrown by a slip. The typed word is checked here before any
// request is made, and the platform does not see it. A switch that someone else already moved answers `conflict` (already_engaged, not_engaged): the dialog says so in words and the page reads
// the switches again.
import { useState } from 'react'
import { adminSwitchesApi } from '../../../api/adminSwitches.ts'
import type { SwitchRow } from '../../../api/adminTypesSwitches.ts'
import { isApiError } from '../../../api/errors.ts'
import { t } from '../../../copy/index.ts'
import { FormField, TextInput } from '../../../ui/index.ts'
import { ReasonDialog } from '../modules/ReasonDialog.tsx'
import { moduleShort } from '../modules/words.ts'
import { PANIC_WORD } from './words.ts'

export type SwitchAction = 'engage' | 'release'

export interface SwitchDialogProps {
  /** `panic`, `kill_m1`, `kill_m2` or `kill_m3` */
  name: string
  action: SwitchAction
  onClose: () => void
  /** the switch as the platform now holds it */
  onDone: (row: SwitchRow) => void
  /** the platform said the switch is not as this page thought (another administrator moved it): read the switches again */
  onStale: () => void
}

/** "panic" or "kill" for the lines of the catalogue, and the module's short name for a kill switch. */
function kindOf(name: string): { kind: 'panic' | 'kill'; module: string } {
  return name === 'panic' ? { kind: 'panic', module: '' } : { kind: 'kill', module: moduleShort(name.replace(/^kill_/, '')) }
}

export function SwitchDialog({ name, action, onClose, onDone, onStale }: SwitchDialogProps) {
  const { kind, module } = kindOf(name)
  const [typed, setTyped] = useState('')
  const [typedError, setTypedError] = useState<string | null>(null)
  const needsWord = action === 'engage'
  const vars = { module, word: PANIC_WORD }

  const check = (): boolean => {
    if (!needsWord) return true
    const ok = typed.trim() === PANIC_WORD
    setTypedError(ok ? null : t('admin.switches.confirm.mismatch', vars))
    return ok
  }

  const submit = async (reason: string) => {
    try {
      const answer = await (action === 'engage' ? adminSwitchesApi.engage(name, reason) : adminSwitchesApi.release(name, reason))
      onDone(answer.switch)
    } catch (err) {
      if (isApiError(err) && err.code === 'conflict') onStale()
      throw err
    }
  }

  return (
    <ReasonDialog
      open
      title={t(`admin.switches.dialog.${action}.${kind}`, vars)}
      description={t(`admin.switches.dialog.${action}.${kind}.about`, vars)}
      confirmLabel={t(`admin.switches.go.${action}.${kind}`, vars)}
      confirmVariant={needsWord ? 'danger' : 'primary'}
      onClose={onClose}
      beforeSubmit={check}
      onSubmit={submit}
    >
      {needsWord && (
        <FormField label={t('admin.switches.confirm.label', vars)} hint={t('admin.switches.confirm.hint', vars)} error={typedError} required>
          <TextInput name="confirm" autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={(e) => setTyped(e.target.value)} />
        </FormField>
      )}
    </ReasonDialog>
  )
}
