import { usePermissions } from './permissions'

// Preserve legacy controls until activation. A missing authenticated snapshot
// fails closed via can(), just like other permission-gated actions.
export function useCanExport() {
  const { view, can } = usePermissions()
  return view?.active === false || can('export')
}
