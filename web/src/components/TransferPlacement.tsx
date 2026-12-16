import { createContext, useContext, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import TransfersDock from './TransfersDock'

const Placement = createContext<((node: HTMLDivElement | null) => void) | null>(null)

// A single dock owns the controls and the existing transfer subscription. The
// desktop Home registers a destination only while its layout is mounted.
export function TransferPlacement({ children }: { readonly children: ReactNode }) {
  const [target, setTarget] = useState<HTMLDivElement | null>(null)
  return (
    <Placement.Provider value={setTarget}>
      {children}
      {target ? createPortal(<TransfersDock inline />, target) : <TransfersDock />}
    </Placement.Provider>
  )
}

export function HomeTransferSlot() {
  const register = useContext(Placement)
  return <div className="empty:hidden" ref={register} />
}
