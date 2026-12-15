// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from "vitest"
import { cleanup, fireEvent, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router-dom"
import i18n from "../../lib/i18n"
import { PermissionsProvider } from "../../auth/permissions"
import PermissionScreen from "./PermissionScreen"

const apiMock = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock("../../api/http", () => ({ api: apiMock }))
const auth = vi.hoisted(() => ({ user: { id: 1, role: "user" }, enabled: true }))
vi.mock("../../auth/AuthContext", () => ({ useAuth: () => auth }))

beforeEach(async () => { await i18n.changeLanguage("en-US") })
afterEach(() => { cleanup(); vi.resetAllMocks() })

const open = (path: string) => render(
  <MemoryRouter initialEntries={[path]}>
    <PermissionsProvider><PermissionScreen><p>the page</p></PermissionScreen></PermissionsProvider>
  </MemoryRouter>,
)

it.each(["/", "/downloads"])("offers to try again when permissions do not load (%s)", async path => {
  apiMock.get.mockRejectedValueOnce(new Error("offline"))
  apiMock.get.mockResolvedValue({ data: { active: true, version: 1, role: "user", permissions: { downloads: true }, overrides: {} } })
  open(path)
  fireEvent.click(await screen.findByRole("button", { name: i18n.t("access.retry") }))
  expect(await screen.findByText("the page")).toBeTruthy()
  expect(apiMock.get).toHaveBeenCalledTimes(2)
})

it("keeps the account settings reachable meanwhile", async () => {
  apiMock.get.mockRejectedValue(new Error("offline"))
  open("/settings")
  expect(await screen.findByText("the page")).toBeTruthy()
})

it("still says no to a screen the account may not use", async () => {
  apiMock.get.mockResolvedValue({ data: { active: true, version: 1, role: "guest", permissions: {}, overrides: {} } })
  open("/downloads")
  expect(await screen.findByText(i18n.t("access.no_access"))).toBeTruthy()
})
