import { useEffect } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { receiveMagnet } from '../lib/incomingQueue'

// Target of the browser's magnet: handler. It is outside ProtectedRoute so the
// link is queued before the login redirect, and it leaves the URL at once. The
// parameter is called `magnet` because the server's access log masks that name.
export default function IncomingPage() {
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const value = params.get('magnet')
  useEffect(() => {
    receiveMagnet(value)
    navigate('/downloads', { replace: true })
    // One-shot: the redirect drops `value`, which must not count as a new link.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return null
}
