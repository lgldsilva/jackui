import { expect, test } from '@playwright/test'

test.use({ locale: 'pt-BR', serviceWorkers: 'block' })

const entries = ['Coletânea', 'Ubuntu', 'Debian'].map((name, i) => ({
  name, id: i+1, infoHash: String(i+1).repeat(40), fileIndex: 0, filePath: name, fileSize: 1024,
  status: 'downloading', bytesDownloaded: 512, progress: 0.5,
  magnet: 'magnet:?tr=https://common.test/private' + (i ? '' : '&tr=https://amigos-share.club/private'),
}))

for (const width of [320,390,1440]) {
  test('Manager scoped commands and details at ' + width, async ({page}) => {
    const writes: unknown[] = []
    await page.setViewportSize({ width, height: 900 })
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const req = route.request()
      const path = new URL(req.url()).pathname
      if (req.method() !== 'GET') writes.push(req.postDataJSON())
      const fixtures: Record<string,unknown> = {
        '/api/auth/config': { enabled:false },
        '/api/downloads': entries,
        '/api/downloads/peer-port': { vpn:'mismatch', listen:50234, forwarded:50231 },
      }
      return route.fulfill({ json: fixtures[path] ?? [] })
    })
    await page.goto('/downloads')
    await expect(page.locator('.dm-row')).toHaveCount(3)
    await expect(page.locator('.dm footer')).toContainText('VPN divergente')
    const first = page.locator('.dm-hit').first()
    await first.click({button:'right'})
    await page.locator('.dm-menu').getByText('Trackers').click()
    await expect(page.locator('.dm-detail-body')).toContainText('common.test')
    await expect(page.locator('.dm-detail-body')).not.toContainText('private')
    await page.locator('.dm-tabs button').last().click()
    if (width < 1000) await page.locator('.dm-toggle').click()
    await page.locator('.dm aside').getByText('amigos-share.club').click()
    await expect(page.locator('.dm-row')).toHaveCount(1)
    await page.locator('.dm-head input').first().check()
    await page.getByRole('button',{name:'Pausar',exact:true}).click()
    await expect(page.getByRole('dialog')).toContainText('H&R')
    await page.getByRole('dialog').getByText('Cancelar').click()
    expect(writes).toEqual([])
    await page.getByRole('button',{name:'Pausar',exact:true}).click()
    await page.getByRole('dialog').getByRole('button',{name:'Pausar'}).click()
    await expect.poll(()=>writes).toEqual([{ids:[1]}])
    expect(await page.evaluate(()=>document.body.scrollWidth)).toBeLessThanOrEqual(width)
  })
}

test('Never reuse all-users rows after switching to a failing personal list', async ({page}) => {
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/downloads') return route.fulfill({status:503,json:{error:'offline'}})
    const fixtures: Record<string,unknown> = {
      '/api/auth/config':{enabled:false}, '/api/downloads/all':[{...entries[0],userId:82}],
    }
    return route.fulfill({json:fixtures[path]??[]})
  })
  await page.goto('/downloads?users=all')
  await expect(page.getByRole('heading',{name:'Coletânea'})).toBeVisible()
  await page.getByRole('button',{name:'Gerenciador',exact:true}).click()
  await expect(page.locator('.dm')).toBeVisible()
  await expect(page.locator('.dm-row')).toHaveCount(0)
})

test('Archived Drive entries survive switching from a paused filter', async ({page}) => {
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const fixtures: Record<string,unknown> = {
      '/api/auth/config':{enabled:false},
      '/api/publication/destinations':[{accountId:'a',logicalId:'b'}],
      '/api/publication/intents':[{name:'Archive',assetId:'asset',id:'one',state:'remote_verified',archivedAt:'2026-12-15'}],
    }
    return route.fulfill({json:fixtures[new URL(route.request().url()).pathname]??[]})
  })
  await page.goto('/downloads')
  await page.locator('.dm aside').getByText('Pausados').click()
  await page.locator('.dm aside').getByText('Arquivados').click()
  await expect(page.locator('.dm-row .dm-state')).toHaveText('Arquivados')
})

test('Queue remembers columns, sorts and selects only search results', async ({page}) => {
  await page.setViewportSize({width:1366,height:768})
  await page.route(/^https?:\/\/[^/]+\/api\//, route => {
    const fixtures: Record<string,unknown> = {
      '/api/auth/config':{enabled:false}, '/api/downloads':entries,
    }
    return route.fulfill({json:fixtures[new URL(route.request().url()).pathname]??[]})
  })
  await page.goto('/downloads')
  const table = page.locator('.dm-grid')
  await expect(table.locator(".dm-row")).toHaveCount(3)
  expect(await table.evaluate(el=>el.scrollWidth <= el.clientWidth)).toBe(true)
  await table.locator('.dm-head .dm-name button').dblclick()
  await expect(table.locator('.dm-row .dm-name').first()).toHaveText('Ubuntu')
  const size = table.locator('.dm-head .dm-size')
  const before = await size.boundingBox()
  if (!before) throw Error('Missing size header')
  const x = before.x + before.width - 3
  await page.mouse.move(x,before.y+5)
  await page.mouse.down()
  await page.mouse.move(x+30,before.y+5)
  await page.mouse.up()
  await table.locator('.dm-columns').click()
  await page.getByRole('menuitemcheckbox',{name:'Ratio'}).click()
  await page.keyboard.press('Escape')
  await page.reload()
  await expect(table.locator('.dm-row')).toHaveCount(3)
  await expect(table.locator('.dm-ratio')).toHaveCount(0)
  expect((await size.boundingBox())?.width).toBeGreaterThan(before.width)
  await page.getByRole('searchbox').fill('Ubuntu')
  await table.locator('.dm-head input').first().check()
  await expect(table.locator('.dm-row input:checked')).toHaveCount(1)
  await page.getByRole('searchbox').clear()
  await expect(table.locator('.dm-row input:checked')).toHaveCount(0)
})

for (const role of ['primary','edge','unknown']) {
  test('Local seed commands require a matching primary swarm (' + role + ')', async ({page}) => {
    await page.setViewportSize({width:1440,height:900})
    const calls: string[] = []
    const file = {...entries[0],status:'completed',progress:1,bytesDownloaded:1024}
    let paused=false
    await page.route(/^https?:\/\/[^/]+\/status$/,route=>route.fulfill({json:{role}}))
    await page.route(/^https?:\/\/[^/]+\/api\//, route => {
      const req = route.request()
      const path = new URL(req.url()).pathname
      if (req.method() !== 'GET') {
        calls.push(path)
        paused=path.endsWith('/pause')
      }
      const fixtures: Record<string,unknown> = {
        '/api/auth/config':{enabled:false}, '/api/downloads':[file],
        '/api/stream/active':[{...file,status:paused?'paused':'seeding',upRate:20,downRate:0,seeders:0,files:[]}],
      }
      return route.fulfill({json:fixtures[path]??[]})
    })
    await page.goto('/downloads')
    const state = page.locator('.dm-row .dm-state')
    const pause = page.locator('.dm-bar [aria-label="Pausar"]')
    const resume = page.locator('.dm-bar [aria-label="Retomar"]')
    await expect(state).toHaveText(role==='primary'?'Semeando':'Concluídos')
    await page.locator('.dm-row input').check()
    if (role!=='primary') {
      await expect(pause).toBeDisabled()
      await expect(resume).toBeDisabled()
      expect(calls).toEqual([])
      return
    }
    await pause.click()
    await page.getByRole('dialog').getByRole('button',{name:'Pausar'}).click()
    await expect(state).toHaveText('Pausados')
    await page.locator('.dm aside').getByText('Pausados').click()
    await page.locator('.dm-hit').click({button:'right'})
    await expect(page.locator('.dm-menu')).toBeVisible()
    await expect(page.locator('[data-submenu=priority]')).toHaveCount(0)
    await page.keyboard.press('Escape')
    await page.locator('.dm-row input').check()
    await resume.click()
    await page.getByRole('dialog').getByRole('button',{name:'Retomar'}).click()
    await expect.poll(()=>calls).toEqual(['/api/stream/'+file.infoHash+'/pause','/api/stream/'+file.infoHash+'/resume'])
  })
}
