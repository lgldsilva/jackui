// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import i18n from '../../lib/i18n'
import ExternalMountsCard from '../ExternalMountsCard'
import UsersAdminCard from '../UsersAdminCard'
import { ConfirmProvider } from '../ConfirmDialog'
import { PermissionsProvider, usePermissions } from '../../auth/permissions'
import { api, fetchMediaToken, withToken } from '../../api/http'
import { FolderRules, SharedFiles, FolderAccess } from './Folders'
import { Preview, PermissionEditor } from './Policy'

const apiMock = vi.hoisted(() => ({
  get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), delete: vi.fn(),
}))
vi.mock('../../api/http', () => ({ api: apiMock, fetchMediaToken: vi.fn(), withToken: vi.fn() }))
const auth = vi.hoisted(() => ({ user: { id: 1, role: 'admin' }, isAdmin: true, enabled: true }))
vi.mock('../../auth/AuthContext', () => ({ useAuth: () => auth }))
const guest = { id: 3, username: 'Mo', role: 'guest' as const, email: '', status: 'active' as const, emailVerified: true, ntfyTopic: '', createdAt: '' }
const person = { ...guest, id: 2, username: 'Leo', role: 'user' as const }
const policy = { active: true, version: 5, role: 'admin', permissions: { play: true, search: false }, overrides: {} }

beforeEach(async () => {
  await i18n.changeLanguage('en-US')
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  apiMock.get.mockImplementation(async (path: string) => {
    if (path === '/mounts') return { data: [{ name: 'Home', path: '/home' }] }
    if (path === '/auth/users') return { data: [guest, person] }
    if (path === '/admin/permissions/resources') return { data: [] }
    if (path === '/shares') return { data: [] }
    if (path === '/local/mounts') return { data: [{ name: 'Private', userSubpath: true }, { name: 'Common' }] }
    return { data: policy }
  })
})
afterEach(() => { cleanup(); vi.resetAllMocks(); vi.unstubAllGlobals() })

function Probe() {
  const { can, loading } = usePermissions()
  return <p>{loading ? 'loading' : [can('play'), can('search'), can('missing')].join(',')}</p>
}

it('shares one snapshot and refuses unknown actions', async () => {
  render(<PermissionsProvider><Probe /><Probe /></PermissionsProvider>)
  expect(await screen.findAllByText('true,false,false')).toHaveLength(2)
  expect(api.get).toHaveBeenCalledTimes(1)
})

it('fails closed when the policy service is unavailable', async () => {
  apiMock.get.mockRejectedValue(new Error())
  render(<PermissionsProvider><Probe /></PermissionsProvider>)
  expect(await screen.findByText('false,false,false')).toBeTruthy()
})

it('prevents a restricted mount from being saved without users', async () => {
  render(<ExternalMountsCard />)
  fireEvent.click(await screen.findByText(i18n.t('mounts.vis_restricted')))
  const save = screen.getByText(i18n.t('mounts.save'))
  fireEvent.click(save)
  expect(api.put).not.toHaveBeenCalled()
  fireEvent.focus(screen.getByPlaceholderText(i18n.t('mounts.search_user_placeholder')))
  fireEvent.click(screen.getByText('Mo'))
  fireEvent.click(save)
  await waitFor(() => expect(api.put).toHaveBeenCalledWith('/mounts', [expect.objectContaining({restricted:true, allowedUsers:['Mo']})]))
})

it('identifies guests and supports guest creation and invitation', async () => {
  render(<ConfirmProvider><UsersAdminCard /></ConfirmProvider>)
  await screen.findByText('Mo')
  expect(screen.getByText(/· Guest/)).toBeInTheDocument()
  expect(screen.getAllByRole('option',{name:'Guest'}).length).toBeGreaterThanOrEqual(2)
})

it('saves overrides with the reviewed version without copying inherited permissions', async () => {
  render(<PermissionEditor account={person} onChanged={vi.fn()} />)
  fireEvent.change(await screen.findByRole('combobox',{ name:'External search' }),{target:{value:'deny'}})
  fireEvent.click(screen.getByText('Save permissions'))
  await waitFor(() => expect(api.put).toHaveBeenCalledWith('/auth/users/2/permissions', { overrides: { search: false }, version: 5 }))
})

it('requires consent before activating the exact preview', async () => {
  apiMock.get.mockResolvedValue({ data:{digest:'f12',active:false,users:[{...guest,changes:['play only']}]}})
  render(<ConfirmProvider><Preview /></ConfirmProvider>)
  await screen.findByText('play only')
  fireEvent.click(screen.getByText('Activate permissions'))
  expect(api.post).not.toHaveBeenCalled()
  fireEvent.click(screen.getByText('Activate'))
  await waitFor(()=>expect(api.post).toHaveBeenCalledWith('/admin/permissions/activate',{digest:'f12'}))
})

it('only offers owner sharing for private mounts by username', async () => {
  render(<ConfirmProvider><FolderRules /></ConfirmProvider>)
  await screen.findByRole('option', { name: 'Private' })
  expect(screen.queryByRole('option', { name: 'Common' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Library'),{target:{value:'Private'}})
  fireEvent.change(screen.getByLabelText('Username'),{target:{value:'Mo'}})
  fireEvent.change(screen.getByLabelText('Subfolder'),{target:{value:'Films/Action'}})
  fireEvent.click(screen.getByText('Share folder'))
  await waitFor(()=>expect(api.post).toHaveBeenCalledWith('/shares', expect.objectContaining({mount:'Private',path:'Films/Action',username:'Mo',actions:['list','play']})))
})

it('navigates only within the incoming share', async () => {
  apiMock.get.mockResolvedValue({data:[{name:'Film',isDir:true}]})
  render(<SharedFiles endpoint="/shares/5" />)
  fireEvent.click(await screen.findByText('Film'))
  await waitFor(()=>expect(api.get).toHaveBeenCalledWith('/shares/5/files', expect.objectContaining({params:{path:'Film'}})))
})

function renderFolders() {
  render(<ConfirmProvider><PermissionsProvider><Probe /><FolderAccess /></PermissionsProvider></ConfirmProvider>)
}

it('keeps folder data unloaded while activation is pending', async () => {
  apiMock.get.mockResolvedValueOnce({ data: { ...policy, active: false, permissions: { play: true, share: true, admin: true } } })
  renderFolders()
  await screen.findByText('true,false,false')
  expect(screen.queryByText('Shared folders')).toBeNull()
  expect(screen.queryByText('Common folder permissions')).toBeNull()
  expect(api.get).toHaveBeenCalledTimes(1)
})

const incoming = { id: 6, username: 'Leo', path: 'Cinema', mount: 'Private', incoming: true, actions: ['list','play'] }

it('browses as a recipient without management rights and uses scoped media URLs', async () => {
  apiMock.get.mockResolvedValueOnce({ data: policy })
    .mockResolvedValueOnce({ data: [incoming] })
    .mockResolvedValueOnce({ data: [{ name: 'A & B.mp4', isDir: false, isPlayable: true }] })
  vi.mocked(fetchMediaToken).mockResolvedValue('media')
  vi.mocked(withToken).mockReturnValue('/signed')
  renderFolders()
  fireEvent.click(await screen.findByText('Open folder'))
  expect(screen.queryByText('Common folder permissions')).toBeNull()
  expect(screen.queryByText('Share folder')).toBeNull()
  expect(screen.queryByText('Revoke')).toBeNull()
  expect(api.get).not.toHaveBeenCalledWith('/local/mounts')
  fireEvent.click(await screen.findByText('A & B.mp4'))
  expect(await screen.findByLabelText('A & B.mp4')).toHaveAttribute('src', '/signed')
  expect(withToken).toHaveBeenCalledWith('/api/shares/6/media?path=A%20%26%20B.mp4', 'media')
  fireEvent.click(screen.getByText('Close folder'))
  expect(screen.queryByLabelText('A & B.mp4')).toBeNull()
})

it('never requests media from a list-only share', async () => {
  apiMock.get.mockResolvedValueOnce({ data: policy })
    .mockResolvedValueOnce({ data: [{ ...incoming, actions: ['list'] }] })
    .mockResolvedValueOnce({ data: [{ name: 'Movie.mp4', isPlayable: true }] })
  renderFolders()
  fireEvent.click(await screen.findByText('Open folder'))
  fireEvent.click(await screen.findByText('Movie.mp4'))
  expect(fetchMediaToken).not.toHaveBeenCalled()
})

it('allows owners to revoke after losing play and requires confirmation', async () => {
  apiMock.get.mockResolvedValueOnce({ data: { ...policy, permissions: { share: true } } })
    .mockResolvedValueOnce({ data: [{ ...incoming, incoming: false }] })
  apiMock.delete.mockResolvedValue({})
  renderFolders()
  fireEvent.click(await screen.findByText('Revoke'))
  expect(api.delete).not.toHaveBeenCalled()
  expect(api.get).not.toHaveBeenCalledWith('/local/mounts')
  fireEvent.click(screen.getByText('Revoke access'))
  await screen.findByText('No shared folders yet.')
  expect(api.delete).toHaveBeenCalledWith('/shares/6')
})

const commonRule = { path: 'Films', actions: ['list'], deny: true }
const existing = { userId: 2, mount: 'Home', version: 8, rules: [commonRule] }

async function openCommonRules() {
  apiMock.get.mockResolvedValueOnce({ data: { ...policy, permissions: { admin: true } } })
    .mockResolvedValueOnce({ data: [person] })
    .mockResolvedValueOnce({ data: [{ name: 'Home' }, { name: 'Personal', userSubpath: true }] })
    .mockResolvedValueOnce({ data: [existing] })
  renderFolders()
  fireEvent.click(await screen.findByText('Common folder permissions'))
  fireEvent.change(await screen.findByLabelText('Account'), { target: { value: '2' } })
  expect(screen.queryByRole('option', { name: 'Personal' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Common library'), { target: { value: 'Home' } })
}

it('saves common folder rules with the reviewed version and preserves other paths', async () => {
  await openCommonRules()
  expect(screen.getByLabelText('List files')).toBeChecked()
  fireEvent.click(screen.getByText('Add rule'))
  expect(screen.getByText('Save folder rules')).toBeDisabled()
  fireEvent.change(screen.getAllByLabelText(/Subfolder/)[1], { target: { value: 'Films/Public' } })
  fireEvent.change(screen.getAllByLabelText('Effect')[1], { target: { value: 'allow' } })
  fireEvent.click(screen.getAllByLabelText('Play')[1])
  const rules = [commonRule, { path: 'Films/Public', actions: ['play'], deny: false }]
  apiMock.put.mockResolvedValue({ data: { ...existing, rules, version: 9 } })
  fireEvent.click(screen.getByText('Save folder rules'))
  await screen.findByText('Folder rules saved.')
  expect(api.put).toHaveBeenCalledWith('/admin/permissions/resources', { ...existing, rules })
  fireEvent.click(screen.getAllByText('Remove rule')[1])
  fireEvent.click(screen.getByText('Save folder rules'))
  await waitFor(() => expect(api.put).toHaveBeenLastCalledWith('/admin/permissions/resources', { ...existing, version: 9 }))
})

it('offers a fresh server copy on concurrent changes and never silently overwrites', async () => {
  await openCommonRules()
  apiMock.put.mockRejectedValueOnce({ response: { status: 409 } })
  fireEvent.click(screen.getByText('Remove rule'))
  fireEvent.click(screen.getByText('Save folder rules'))
  await screen.findByRole('alert')
  expect(screen.getByText('Save folder rules')).toBeDisabled()
  fireEvent.click(screen.getByText('Refresh list'))
  await screen.findByLabelText('Common library')
  expect(api.get).toHaveBeenLastCalledWith('/admin/permissions/resources')
  expect(api.put).toHaveBeenCalledTimes(1)
})

it('recovers from a revoked or temporarily unavailable folder without exposing stale entries', async () => {
  apiMock.get.mockRejectedValueOnce(new Error())
    .mockResolvedValueOnce({ data: [{ name: 'Child', isDir: true }] })
    .mockResolvedValueOnce({ data: null })
    .mockResolvedValueOnce({ data: [] })
  render(<SharedFiles endpoint="/shares/8" />)
  fireEvent.click(await screen.findByText('Try again'))
  fireEvent.click(await screen.findByText('Child'))
  await screen.findByText('Empty folder')
  fireEvent.click(screen.getByText(/Back · Child/))
  await screen.findByText('Empty folder')
  expect(api.get).toHaveBeenLastCalledWith('/shares/8/files', { params: { path: '' } })
})

it('requires media credentials, then offers retry if the browser cannot play the file', async () => {
  apiMock.get.mockResolvedValueOnce({ data: [{ name: 'Movie.mkv', isPlayable: true }] })
  vi.mocked(fetchMediaToken).mockResolvedValueOnce('').mockResolvedValue('media')
  vi.mocked(withToken).mockReturnValue('/signed')
  render(<SharedFiles endpoint="/shares/8" />)
  fireEvent.click(await screen.findByText('Movie.mkv'))
  fireEvent.click(await screen.findByText('Try again'))
  fireEvent.error(await screen.findByLabelText('Movie.mkv'))
  expect(screen.getByRole('alert')).toHaveTextContent('Playback failed')
  fireEvent.click(screen.getByText('Try again'))
  await screen.findByLabelText('Movie.mkv')
})

it('keeps an unavailable share list distinct from no libraries and no shares', async () => {
  apiMock.get.mockResolvedValueOnce({ data: null }).mockResolvedValueOnce({ data: null })
  render(<FolderRules />)
  await screen.findByText('No shared folders yet.')
  expect(screen.getByText('You have no personal libraries to share.')).toBeInTheDocument()
  expect(screen.queryByText('Share folder')).toBeNull()
})

it('allows administrators to review failed saves and retry the same version', async () => {
  await openCommonRules()
  apiMock.put.mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ data: { ...existing, rules: [], version: 9 } })
  fireEvent.click(screen.getByLabelText('List files'))
  expect(screen.getByText('Save folder rules')).toBeDisabled()
  fireEvent.click(screen.getByText('Remove rule'))
  fireEvent.click(screen.getByText('Save folder rules'))
  await screen.findByRole('alert')
  fireEvent.click(screen.getByText('Save folder rules'))
  await screen.findByText('Folder rules saved.')
  expect(api.put).toHaveBeenLastCalledWith('/admin/permissions/resources', { ...existing, rules: [] })
})
