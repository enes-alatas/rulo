import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { modelOptions, type ModelOption } from './options'

// useModelOptions is the model dropdown's options, the same in New loop and
// on the loop page. Until the list loads, and on a hub without the route, it
// is the four families with their descriptions, so the form is never empty.
// The stream's models frame keeps it fresh as resolutions land (#332).
// login is the Claude login the loop runs on, whose models it offers
// (#2006): "" or "default" for the default, null for none (a bare loop).
// The list itself names the default "default".
export function useModelOptions(login?: string | null): ModelOption[] {
  const { data } = useQuery({ queryKey: ['models'], queryFn: api.models })
  return modelOptions(data, login)
}

// The model a form keeps once its options change (#2006): the choice while
// the options still offer it, or Custom…, and otherwise the default, as a
// select with no matching option would show anyway.
export function keptModel(model: string, options: ModelOption[]): string {
  return model === '__custom__' || options.some((o) => o.value === model) ? model : ''
}

// The options of a model <select>: the ungrouped ones first, then each
// group under its <optgroup> label, in the order they came.
export function ModelChoices({ options }: { options: ModelOption[] }) {
  const groups = [...new Set(options.flatMap((o) => (o.group ? [o.group] : [])))]
  const option = (o: ModelOption) => (
    <option key={o.value} value={o.value}>
      {o.label}
    </option>
  )
  return (
    <>
      {options.filter((o) => !o.group).map(option)}
      {groups.map((group) => (
        <optgroup key={group} label={group}>
          {options.filter((o) => o.group === group).map(option)}
        </optgroup>
      ))}
    </>
  )
}
