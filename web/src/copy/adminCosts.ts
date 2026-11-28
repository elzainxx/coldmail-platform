// The copy of the admin area 'costs' (Phase 7): the table of unit costs, the edit form with its reason, and the history of one unit. The operator's wording (decision 18).
// The reason field's own lines are the users area's (admin.users.reason.*): one wording for every change that asks why.
import type { AreaCopy } from './types.ts'

export const adminCosts = {
  'admin.costs.title': 'Unit costs',
  'admin.costs.intro': 'What each unit of work costs in credits. A change applies to jobs confirmed after it and never to a job that is already confirmed.',
  'admin.costs.loadError': 'The unit costs could not be loaded.',
  'admin.costs.empty': 'There are no units yet.',

  'admin.costs.table.caption': 'Unit costs',
  'admin.costs.col.unit': 'Unit',
  'admin.costs.col.module': 'Module',
  'admin.costs.col.description': 'What it covers',
  'admin.costs.col.cost': 'Cost in credits',
  'admin.costs.col.changedBy': 'Last changed by',
  'admin.costs.col.changedAt': 'Last changed',
  'admin.costs.col.actions': 'Actions',
  'admin.costs.neverChanged': 'Not changed since it was set up',
  'admin.costs.edit': 'Edit',
  'admin.costs.editFor': 'Edit the cost of {unit}',
  'admin.costs.historyButton': 'History',
  'admin.costs.historyFor': 'Show the history of {unit}',

  // ---- the edit form ----
  'admin.costs.edit.title': 'Edit the cost of {unit}',
  'admin.costs.edit.current': 'The cost is now {cost} credits.',
  'admin.costs.edit.cost': 'New cost in credits',
  'admin.costs.edit.costHint': 'A whole number from 1 to 1,000,000. It applies to jobs confirmed after you save.',
  'admin.costs.edit.vendorHint': 'The vendor fallback must stay above 1 credit, so enter 2 or more.',
  'admin.costs.edit.invalid': 'Enter a whole number from 1 to 1,000,000.',
  'admin.costs.edit.vendorRule': 'The vendor fallback must cost more than 1 credit.',
  'admin.costs.edit.unchanged': 'That is the cost the unit has now. Enter a different cost.',
  'admin.costs.edit.submit': 'Save the new cost',
  'admin.costs.edit.cancel': 'Cancel the change',
  'admin.costs.edit.done': 'The cost of {unit} is now {cost} credits. Jobs confirmed from now on use it.',

  // ---- the history of one unit ----
  'admin.costs.history.title': 'History of {unit}',
  'admin.costs.history.caption': 'Changes of the cost of {unit}, newest first',
  'admin.costs.history.col.old': 'Old cost',
  'admin.costs.history.col.new': 'New cost',
  'admin.costs.history.col.by': 'Changed by',
  'admin.costs.history.col.reason': 'Reason',
  'admin.costs.history.col.when': 'When',
  'admin.costs.history.first': 'First value',
  'admin.costs.history.noAdmin': 'The platform',
  'admin.costs.history.empty': 'There is no history for this unit yet.',
  'admin.costs.history.loadError': 'The history of this unit could not be loaded.',
  'admin.costs.history.close': 'Close the history',
} as const satisfies AreaCopy<'admin.costs'>
