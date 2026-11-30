// The primitives the reskin adds (Pill, Stat, StatusDot, SegmentedBar, Avatar, Chip, Section) and the look of the older ones that the design fixes in markup (the card's ring and radius, the page
// title in the serif, the 48 px fields, the table that scrolls inside its card). A test of a class name here is a test of the design's shape (the tokens are tokens.test.ts); behaviour is asserted
// by role and name, and every property has a paired control.
import { fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Avatar, Card, Checkbox, Chip, FormField, initialsOf, PageHeader, Pill, SegmentedBar, Section, Select, Stat, StatusDot, Table, Tabs, TextArea, TextInput, type PillOption } from './index.ts'

const OPTIONS: readonly PillOption[] = [
  { value: 'all', label: 'All', count: 120 },
  { value: 'valid', label: 'Valid', count: 100 },
  { value: 'risky', label: 'Risky', count: 20 },
]

function Controlled({ onChange = () => {} }: { onChange?: (v: string) => void }) {
  const [value, setValue] = useState('all')
  return (
    <Pill
      label="Show results"
      options={OPTIONS}
      value={value}
      onChange={(v) => {
        setValue(v)
        onChange(v)
      }}
    />
  )
}

describe('Pill', () => {
  it('is a radio group with a name, one radio per option, and the chosen one checked', () => {
    render(<Controlled />)
    const group = screen.getByRole('radiogroup', { name: 'Show results' })
    const radios = within(group).getAllByRole('radio')
    expect(radios.map((r) => r.textContent)).toEqual(['All120', 'Valid100', 'Risky20'])
    expect(radios.map((r) => r.getAttribute('aria-checked'))).toEqual(['true', 'false', 'false'])
    expect(radios.map((r) => r.getAttribute('tabindex'))).toEqual(['0', '-1', '-1']) // one tab stop: the chosen option
  })

  it('a click chooses, and only that option is checked afterwards', () => {
    const onChange = vi.fn()
    render(<Controlled onChange={onChange} />)
    fireEvent.click(screen.getByRole('radio', { name: /Risky/ }))
    expect(onChange).toHaveBeenCalledWith('risky')
    expect(screen.getByRole('radio', { name: /Risky/ })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: /^All/ })).toHaveAttribute('aria-checked', 'false')
  })

  it('the arrow keys, Home and End move the choice and the focus, and wrap around', () => {
    render(<Controlled />)
    const first = screen.getByRole('radio', { name: /^All/ })
    first.focus()
    fireEvent.keyDown(first, { key: 'ArrowRight' })
    expect(screen.getByRole('radio', { name: /^Valid/ })).toHaveFocus()
    expect(screen.getByRole('radio', { name: /^Valid/ })).toHaveAttribute('aria-checked', 'true')
    fireEvent.keyDown(screen.getByRole('radio', { name: /^Valid/ }), { key: 'End' })
    expect(screen.getByRole('radio', { name: /Risky/ })).toHaveFocus()
    fireEvent.keyDown(screen.getByRole('radio', { name: /Risky/ }), { key: 'ArrowRight' })
    expect(screen.getByRole('radio', { name: /^All/ })).toHaveFocus() // wrapped
    fireEvent.keyDown(screen.getByRole('radio', { name: /^All/ }), { key: 'ArrowLeft' })
    expect(screen.getByRole('radio', { name: /Risky/ })).toHaveFocus()
    fireEvent.keyDown(screen.getByRole('radio', { name: /Risky/ }), { key: 'Home' })
    expect(screen.getByRole('radio', { name: /^All/ })).toHaveFocus()
  })

  it('paired control: another key does nothing, and a disabled option is skipped and cannot be chosen', () => {
    const onChange = vi.fn()
    render(
      <Pill
        label="Show"
        value="a"
        onChange={onChange}
        options={[
          { value: 'a', label: 'A' },
          { value: 'b', label: 'B', disabled: true },
          { value: 'c', label: 'C' },
        ]}
      />,
    )
    const a = screen.getByRole('radio', { name: 'A' })
    fireEvent.keyDown(a, { key: 'x' })
    expect(onChange).not.toHaveBeenCalled()
    fireEvent.keyDown(a, { key: 'ArrowRight' })
    expect(onChange).toHaveBeenCalledWith('c')
    expect(screen.getByRole('radio', { name: 'B' })).toBeDisabled()
  })

  it('a value that is none of the options still leaves one tab stop: the first option that can be chosen', () => {
    render(<Pill label="Show" value="none" onChange={() => {}} options={OPTIONS} />)
    expect(screen.getAllByRole('radio').map((r) => r.getAttribute('tabindex'))).toEqual(['0', '-1', '-1'])
  })

  it('is a pill group on the sunk fill with 44 px options, and the chosen one a white pill with a hairline', () => {
    render(<Controlled />)
    expect(screen.getByRole('radiogroup').className).toContain('rounded-pill')
    const [chosen, other] = screen.getAllByRole('radio') as [HTMLElement, HTMLElement]
    expect(chosen.className).toContain('hairline-ring')
    expect(chosen.className).toContain('min-h-11')
    expect(other.className).not.toContain('hairline-ring')
  })
})

describe('Tabs, in the same dress', () => {
  it('keep their roles, and the selected tab is the white pill', () => {
    render(
      <Tabs
        label="Details"
        tabs={[
          { id: 'a', label: 'One', panel: <p>first panel</p> },
          { id: 'b', label: 'Two', panel: <p>second panel</p> },
        ]}
      />,
    )
    expect(screen.getByRole('tablist', { name: 'Details' }).className).toContain('rounded-pill')
    expect(screen.getByRole('tab', { name: 'One' }).className).toContain('hairline-ring')
    expect(screen.getByRole('tab', { name: 'Two' }).className).not.toContain('hairline-ring')
    fireEvent.click(screen.getByRole('tab', { name: 'Two' }))
    expect(screen.getByRole('tabpanel')).toHaveTextContent('second panel')
  })
})

describe('Stat', () => {
  it('is a label with a serif figure, read together, and a hint', () => {
    render(<Stat label="Verification credits" value="12,400" hint="enough for 12,400 addresses" />)
    const term = screen.getByText('Verification credits')
    expect(term.tagName).toBe('DT')
    const figure = screen.getByText('12,400')
    expect(figure.tagName).toBe('DD')
    expect(figure.className).toContain('font-serif')
    expect(figure.className).toContain('tabular-nums')
    expect(figure.className).toContain('text-figure')
    expect(screen.getByText('enough for 12,400 addresses')).toBeInTheDocument()
  })

  it('has a smaller size, and a status dot that is decorative beside the label', () => {
    const { container } = render(<Stat label="Valid" value={90} size="sm" status="valid" />)
    expect(screen.getByText('90').className).toContain('text-figure-sm')
    const dot = container.querySelector('[data-dot]')
    expect(dot).toHaveAttribute('data-dot', 'valid')
    expect(dot).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByText('Valid')).toBeInTheDocument() // the word is still there: colour is never alone
  })

  it('paired control: without a status there is no dot', () => {
    const { container } = render(<Stat label="Credits" value={1} />)
    expect(container.querySelector('[data-dot]')).toBeNull()
  })
})

describe('StatusDot', () => {
  it('is hidden from assistive technology, has the dot colour of its family, and takes a size', () => {
    const { container } = render(<StatusDot status="risky" size={12} />)
    const dot = container.firstElementChild as HTMLElement
    expect(dot).toHaveAttribute('aria-hidden', 'true')
    expect(dot.className).toContain('bg-status-risky-dot')
    expect(dot.style.width).toBe('12px')
    expect(dot.textContent).toBe('')
  })
})

describe('SegmentedBar', () => {
  const segments = [
    { status: 'valid', count: 60 },
    { status: 'risky', count: 30 },
    { status: 'invalid', count: 10 },
    { status: 'unknown', count: 0 },
  ] as const

  it('is one image with the caller\'s sentence as its name, and a segment per status that has any, as wide as its share', () => {
    const { container } = render(<SegmentedBar label="100 addresses: 60 valid, 30 risky, 10 invalid" segments={segments} />)
    expect(screen.getByRole('img', { name: '100 addresses: 60 valid, 30 risky, 10 invalid' })).toBeInTheDocument()
    const parts = [...container.querySelectorAll<HTMLElement>('[data-segment]')]
    expect(parts.map((p) => p.getAttribute('data-segment'))).toEqual(['valid', 'risky', 'invalid']) // the empty one takes no room
    expect(parts.map((p) => p.style.width)).toEqual(['60%', '30%', '10%'])
    expect(parts[0]?.className).toContain('bg-status-valid-dot')
  })

  it('is 6 px high, and with nothing to show the track stays empty', () => {
    const { container } = render(<SegmentedBar label="Nothing yet" segments={[{ status: 'valid', count: 0 }]} />)
    expect(screen.getByRole('img').className).toContain('h-1.5')
    expect(container.querySelectorAll('[data-segment]')).toHaveLength(0)
  })

  it('paired control: two segments of one status are both drawn (the key is not the status alone)', () => {
    const { container } = render(
      <SegmentedBar
        label="Two of a kind"
        segments={[
          { status: 'valid', count: 1 },
          { status: 'valid', count: 1 },
        ]}
      />,
    )
    expect(container.querySelectorAll('[data-segment]')).toHaveLength(2)
  })
})

describe('Avatar and initialsOf', () => {
  it('takes the first letter of the first two words of a name or an address\'s local part', () => {
    expect(initialsOf('Ann Lee')).toBe('AL')
    expect(initialsOf('ann.lee')).toBe('AL')
    expect(initialsOf('ann_lee-jones')).toBe('AL')
    expect(initialsOf('ann+news')).toBe('AN')
    expect(initialsOf('ann')).toBe('A')
    expect(initialsOf('élodie martin')).toBe('ÉM')
  })

  it('gives nothing for a name with no letter in it, and does not trip on the empty string', () => {
    expect(initialsOf('')).toBe('')
    expect(initialsOf(' . _ - ')).toBe('')
  })

  it('is round, decorative and shows the initials', () => {
    const { container } = render(<Avatar name="ann.lee" size={40} />)
    const a = container.firstElementChild as HTMLElement
    expect(a).toHaveAttribute('aria-hidden', 'true')
    expect(a.textContent).toBe('AL')
    expect(a.className).toContain('rounded-full')
    expect(a.style.width).toBe('40px')
  })
})

describe('Chip', () => {
  it('is the champagne field chip, in the mono face only when asked', () => {
    render(
      <>
        <Chip>first_name · there</Chip>
        <Chip mono>{'{{first_name}}'}</Chip>
      </>,
    )
    const plain = screen.getByText('first_name · there')
    expect(plain.className).toContain('bg-chip')
    expect(plain.className).toContain('text-chip-ink')
    expect(plain.className).not.toContain('font-mono')
    expect(screen.getByText('{{first_name}}').className).toContain('font-mono')
  })
})

describe('Section', () => {
  it('is a labelled region with its heading, an optional line and actions', () => {
    render(
      <Section title="In progress" description="Jobs that are running now" actions={<button type="button">View all</button>}>
        <p>the rows</p>
      </Section>,
    )
    const region = screen.getByRole('region', { name: 'In progress' })
    expect(within(region).getByRole('heading', { level: 2, name: 'In progress' })).toBeInTheDocument()
    expect(within(region).getByText('Jobs that are running now')).toBeInTheDocument()
    expect(within(region).getByRole('button', { name: 'View all' })).toBeInTheDocument()
    expect(within(region).getByText('the rows')).toBeInTheDocument()
  })

  it('paired control: without a title it is not a region, and without a heading row it has no heading', () => {
    render(
      <Section>
        <p>only content</p>
      </Section>,
    )
    expect(screen.queryByRole('region')).toBeNull()
    expect(screen.queryByRole('heading')).toBeNull()
  })
})

describe('PageHeader', () => {
  it('has the one h1 in the serif, a meta line and a back link above it, a description and actions', () => {
    render(<PageHeader title="Good morning." meta="Monday 30 November" back={<a href="/jobs">Back to jobs</a>} description="Here is where things stand." actions={<button type="button">New campaign</button>} />)
    const h1 = screen.getByRole('heading', { level: 1, name: 'Good morning.' })
    expect(h1).toHaveAttribute('tabindex', '-1') // the router focuses it
    expect(h1.className).toContain('font-serif')
    expect(h1.className).toContain('text-title')
    expect(h1.className).toContain('md:text-title-lg')
    expect(screen.getByText('Monday 30 November')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to jobs' })).toBeInTheDocument()
    expect(screen.getByText('Here is where things stand.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'New campaign' })).toBeInTheDocument()
  })

  it('leaves 48 px before the first section, and with nothing optional it is the title alone', () => {
    const { container } = render(<PageHeader title="Jobs" />)
    expect(container.firstElementChild?.className).toContain('mb-section')
    expect(container.querySelectorAll('p')).toHaveLength(0)
    expect(screen.getAllByRole('heading')).toHaveLength(1)
  })
})

describe('Card', () => {
  it('is a surface with a hairline ring and a 16 px radius, never a drop shadow, with 24 px of padding (28 px when asked)', () => {
    const { container, rerender } = render(<Card title="Account">body</Card>)
    const card = container.firstElementChild as HTMLElement
    expect(card.className).toContain('hairline-ring')
    expect(card.className).toContain('rounded-card')
    expect(card.className).toContain('bg-surface')
    expect(card.className).not.toMatch(/shadow/)
    expect(screen.getByText('body').className).toContain('p-card')
    expect(screen.getByText('body').className).not.toContain('p-card-lg')
    rerender(
      <Card title="Account" size="lg">
        body
      </Card>,
    )
    expect(screen.getByText('body').className).toContain('p-card-lg')
  })

  it('is a labelled region with its title, and a card without a title is not a region (paired control)', () => {
    const { rerender } = render(<Card title="Billing">x</Card>)
    expect(screen.getByRole('region', { name: 'Billing' })).toBeInTheDocument()
    rerender(<Card>x</Card>)
    expect(screen.queryByRole('region')).toBeNull()
  })
})

describe('the fields', () => {
  it('are 48 px tall with a 12 px radius, the control border and the surface fill', () => {
    render(
      <>
        <FormField label="Name">
          <TextInput />
        </FormField>
        <FormField label="Kind">
          <Select>
            <option>One</option>
          </Select>
        </FormField>
        <FormField label="Notes">
          <TextArea />
        </FormField>
      </>,
    )
    for (const field of [screen.getByRole('textbox', { name: 'Name' }), screen.getByRole('combobox', { name: 'Kind' })]) {
      expect(field.className).toContain('h-12')
      expect(field.className).toContain('rounded-field')
      expect(field.className).toContain('border-control')
      expect(field.className).toContain('bg-surface')
    }
    const area = screen.getByRole('textbox', { name: 'Notes' })
    expect(area.className).toContain('rounded-field')
    expect(area.className).not.toContain('h-12') // a text area grows with its rows
  })

  it('a field in error is marked, with a thicker danger border (the error is also said in words)', () => {
    render(
      <FormField label="Email" error="Enter an address like name@example.com">
        <TextInput />
      </FormField>,
    )
    const input = screen.getByRole('textbox', { name: 'Email' })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(input.className).toContain('aria-[invalid=true]:border-danger')
    expect(screen.getByRole('alert')).toHaveTextContent('Enter an address like name@example.com')
  })

  it('a checkbox is a 44 px row with a 20 px box and its words as its name', () => {
    render(<Checkbox label="Remember me" description="On this device only" />)
    const box = screen.getByRole('checkbox', { name: 'Remember me' })
    expect(box.className).toContain('size-5')
    expect(box.parentElement?.className).toContain('min-h-11')
    expect(box).toHaveAccessibleDescription('On this device only')
  })
})

describe('Table, the card that scrolls inside itself', () => {
  type Row = { id: string; name: string; count: number }
  const columns = [
    { key: 'name', header: 'Name', cell: (r: Row) => r.name, rowHeader: true },
    { key: 'count', header: 'Count', cell: (r: Row) => r.count, align: 'right' as const },
  ]

  it('is a hairline card region (the scrolling area), a table inside it at least 36 rem wide, tabular figures and hairline-soft dividers', () => {
    render(<Table<Row> caption="Your jobs" columns={columns} rows={[{ id: '1', name: 'Spring list', count: 1204 }]} rowKey={(r) => r.id} />)
    const region = screen.getByRole('region', { name: 'Your jobs' })
    expect(region.className).toContain('overflow-auto')
    expect(region.className).toContain('hairline-ring')
    expect(region.className).toContain('rounded-card')
    expect(region.className).toContain('max-w-full')
    const table = within(region).getByRole('table')
    expect(table.className).toContain('min-w-xl') // wider than a phone: the card scrolls, never the page
    expect(table.className).toContain('tabular-nums')
    expect(within(table).getByRole('rowheader', { name: 'Spring list' }).className).toContain('border-hairline-soft')
    expect(within(table).getByRole('cell', { name: '1204' }).className).toContain('text-right')
  })

  it('paired control: its header is sticky, so the rows scroll under it', () => {
    render(<Table<Row> caption="Your jobs" columns={columns} rows={[]} rowKey={(r) => r.id} />)
    for (const h of screen.getAllByRole('columnheader')) expect(h.className).toContain('sticky')
  })
})
