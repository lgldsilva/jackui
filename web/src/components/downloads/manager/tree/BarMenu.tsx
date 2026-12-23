import { useState, type ReactNode } from 'react'
import { MenuDialog, type MenuPoint } from '../MenuDialog'

/** A button and its menu. In the top layer, because the list would clip a
 * popover that is taller than its few rows. */
export function BarMenu({ label, className, button, children }: Readonly<{
  label: string; className: string; button: ReactNode; children: (leave: () => void) => ReactNode
}>) {
  const [menu, setMenu] = useState<MenuPoint>()
  return <>
    <button type="button" className={className} aria-haspopup="menu" aria-label={label} title={label} onClick={e => {
      const box = e.currentTarget.getBoundingClientRect()
      setMenu({ x: box.left, y: box.bottom, opener: e.currentTarget })
    }}>{button}</button>
    {menu && <MenuDialog menu={menu} label={label} close={() => setMenu(undefined)}>{({ leave }) => children(leave)}</MenuDialog>}
  </>
}
