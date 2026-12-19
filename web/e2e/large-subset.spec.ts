import { expect, test, type Page } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const files = Array.from({ length: 5002 }, (_, index) => ({
  index, path: `f${index}.bin`, size: 10, isVideo: index > 0,
}))

async function interceptDownloads(page: Page) {
  const writes: { path: string; fileIndex?: number; files?: { fileIndex: number }[] }[] = []
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path === '/api/auth/config') return route.fulfill({ json: { enabled: false } })
    if (path === '/api/stream/add-file') {
      return route.fulfill({ json: { name: 'Pack', infoHash: 'a'.repeat(40), files, totalSize: 50020 } })
    }
    if (req.method() === 'POST' && (path === '/api/downloads' || path === '/api/downloads/batch')) {
      writes.push({ ...req.postDataJSON(), path })
      return route.fulfill({ json: { id: 1, created: files.slice(1) } })
    }
    return route.fulfill({ json: [] })
  })
  await page.route(/\/(status|healthz)$/u, route => route.fulfill({ json: {} }))
  return writes
}

for (const [width, whole] of [[390, false], [1366, true]] as const) {
  test(`large local selection preserves the user's choice at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 850 })
    const writes = await interceptDownloads(page)
    await page.goto('/downloads')
    await page.getByRole('button', { name: 'Novo download' }).click()
    await page.locator('input[accept=".torrent"]').setInputFiles({
      name: 'pack.torrent', mimeType: 'application/x-bittorrent', buffer: Buffer.from('fixture'),
    })
    const warning = page.getByText(/A seleção parcial cria uma entrada/)
    await expect(warning).toBeVisible()
    expect(await warning.evaluate(el => el.getBoundingClientRect().right <= window.innerWidth)).toBe(true)
    if (whole) {
      await page.getByTitle('Configurar arquivos individuais').click()
      await page.getByPlaceholder(/Filtrar \(ex:/).fill('f12.bin')
      await page.getByRole('button', { name: 'Todos', exact: true }).click()
      await expect(warning).toHaveCount(0)
    }
    await page.getByRole('button', { name: 'Confirmar Downloads' }).click()
    await expect.poll(() => writes.length).toBe(1)
    if (whole) {
      expect(writes[0]).toMatchObject({ path: '/api/downloads', fileIndex: -2 })
    } else {
      expect(writes[0].path).toBe('/api/downloads/batch')
      expect(writes[0].files?.map(f => f.fileIndex)).toEqual(files.slice(1).map(f => f.index))
    }
  })
}
