import { chromium } from 'playwright-core'
const b=await chromium.launch({executablePath:'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',headless:true})
for (const [base,tag] of [['http://127.0.0.1:19080','orig'],['http://127.0.0.1:19090','mine']]){
  const p=await b.newPage()
  await p.goto(base+'/auth/login',{waitUntil:'domcontentloaded'})
  await p.waitForTimeout(2500)
  await p.locator('input:not([type=radio])').nth(0).fill('admin')
  await p.locator('input[type=password]').first().fill('Kuboard123')
  await p.keyboard.press('Enter'); await p.waitForTimeout(3500)
  await p.goto(base+'/home/index',{waitUntil:'domcontentloaded'})
  await p.waitForTimeout(12000)
  const out = await p.evaluate(()=>{
    const items=[...document.querySelectorAll('.message-item')]
    return {count: items.length, first: items[0]?.innerText?.replace(/\n+/g,' | ').slice(0,120) ?? 'NONE'}
  })
  console.log(tag, 'message-items:', out.count, '|', out.first)
  await p.close()
}
await b.close()
