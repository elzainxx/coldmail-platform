// The switch between modules in a section (accounts: module 2 or 3; settings: 1, 2 or 3): a labelled native select, so the keyboard and a screen reader work as they do anywhere.
import type { ModuleId } from '../../../api/adminTypesModules.ts'
import { FormField, Select } from '../../../ui/index.ts'
import { moduleName } from './words.ts'

export interface ModuleSwitchProps<M extends ModuleId> {
  label: string
  value: M
  onChange: (module: M) => void
  modules: readonly M[]
}

export function ModuleSwitch<M extends ModuleId>({ label, value, onChange, modules }: ModuleSwitchProps<M>) {
  return (
    <FormField label={label} className="min-w-64">
      <Select name="module" value={value} onChange={(e) => onChange(e.target.value as M)}>
        {modules.map((m) => (
          <option key={m} value={m}>
            {moduleName(m)}
          </option>
        ))}
      </Select>
    </FormField>
  )
}
