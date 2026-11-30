// The component set. Import from here: `import { Button, FormField, TextInput } from '../../ui/index.ts'`.
//
// THE PRIMITIVES, in the language of the design (tokens: src/design/tokens.css, its header lists the colour, type, space and radius names):
//   Button (variant primary | secondary | ghost | quiet | danger, size md | sm, busy) and buttonClass() for a link that must look like one: pills, 44 px tall at least.
//   IconButton (label required) a round 44 px button. TextInput, TextArea, Select (48 px, 12 px radius), FormField (label, hint, error) and Checkbox.
//   Card (title, actions, padded, size md | lg) a hairline ring, 16 px radius, 24 or 28 px of padding. Table a hairline card that scrolls inside itself. Tabs, Pill, Pagination.
//   PageHeader (title in the serif; optional meta line, back link, description and actions) the one h1; it leaves 48 px before the first section.
//   Dialog, ConfirmDialog, Toast (ToastProvider, useToast), EmptyState, Spinner, CodeBlock, ProgressBar (tone graphite | accent).
//   StatusBadge a word AND a colour: the tint, the ink and a dot of one of the nine status tokens (status.ts: valid, risky, invalid, unknown, sent, bounced, failed, paused, cancelled).
//
// NEW IN THE RESKIN (all optional to use; every older prop and export is unchanged):
//   Pill        <Pill label="Show" value onChange options={[{ value, label, count? }]} />  a filter or segmented control: a radio group of pills (the chosen one a white pill with a hairline).
//   Stat        <Stat label value hint? status? size? />  a serif figure (48 px, or 44 px with size="sm") in tabular figures with its label; `status` puts a dot before the label.
//   StatusDot   <StatusDot status size? />  the decorative dot of a status; always beside the word.
//   SegmentedBar <SegmentedBar label segments={[{ status, count }]} />  a 6 px verdict bar from counts; `label` is the whole sentence (the bar itself is an image to a screen reader).
//   Avatar      <Avatar name size? />  initials in a champagne circle (initialsOf(name) is the helper); decorative.
//   Chip        <Chip mono?>first_name · there</Chip>  the champagne field chip.
//   Section     <Section title? description? actions?>  a titled block; stack sections in `flex flex-col gap-section` (48 px apart).
//
// Spacing utilities the screens use: gap-section / mt-section (48 px between page sections), p-card (24 px) and p-card-lg (28 px) inside a card, max-w-column (720 px, a writing column).
// The page column (max 1120 px, 56 / 64 px of padding, 24 px on a phone) is put around the page by the shell's main region: a page does not add its own.
export { Avatar, initialsOf, type AvatarProps } from './Avatar.tsx'
export { Button, buttonClass, type ButtonProps, type ButtonSize, type ButtonVariant } from './Button.tsx'
export { Card, type CardProps } from './Card.tsx'
export { Checkbox, type CheckboxProps } from './Checkbox.tsx'
export { Chip, type ChipProps } from './Chip.tsx'
export { CodeBlock, type CodeBlockProps } from './CodeBlock.tsx'
export { ConfirmDialog, type ConfirmDialogProps } from './ConfirmDialog.tsx'
export { cx } from './cx.ts'
export { Dialog, type DialogProps } from './Dialog.tsx'
export { EmptyState, type EmptyStateProps } from './EmptyState.tsx'
export { FormField, useControlA11y, type FormFieldProps } from './FormField.tsx'
export { IconButton, type IconButtonProps } from './IconButton.tsx'
export { CloseIcon, CopyIcon, MenuIcon, MoonIcon, SunIcon } from './icons.tsx'
export { PageHeader, type PageHeaderProps } from './PageHeader.tsx'
export { Pagination, useCursorPager, type CursorPager, type PaginationProps } from './Pagination.tsx'
export { Pill, type PillOption, type PillProps } from './Pill.tsx'
export { ProgressBar, type ProgressBarProps } from './ProgressBar.tsx'
export { SegmentedBar, type Segment, type SegmentedBarProps } from './SegmentedBar.tsx'
export { Section, type SectionProps } from './Section.tsx'
export { Select, type SelectProps } from './Select.tsx'
export { Spinner, type SpinnerProps } from './Spinner.tsx'
export { Stat, type StatProps } from './Stat.tsx'
export { StatusBadge, type StatusBadgeProps } from './StatusBadge.tsx'
export { StatusDot, type StatusDotProps } from './StatusDot.tsx'
export { STATUS_FAMILY, STATUS_TOKENS, isStatusToken, jobStatusToken, resultStateToken, type StatusToken } from './status.ts'
export { Table, type Column, type TableProps } from './Table.tsx'
export { Tabs, type TabDef, type TabsProps } from './Tabs.tsx'
export { TextArea, type TextAreaProps } from './TextArea.tsx'
export { TextInput, type TextInputProps } from './TextInput.tsx'
export { ToastProvider, useToast, type ToastApi, type ToastOptions, type ToastTone } from './Toast.tsx'
