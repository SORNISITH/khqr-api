const S = JSON.parse(document.getElementById("settings").textContent)
const $ = (id) => document.getElementById(id)
const t = (text) => S.texts[text] || text
for (const e of document.querySelectorAll("[data-t]")) e.textContent = t(e.textContent)
const money = (p) => new Intl.NumberFormat(S.lang, { style: "currency", currency: p.currency, currencyDisplay: "narrowSymbol", minimumFractionDigits: p.currency == "KHR" ? 0 : 2, maximumFractionDigits: p.currency == "KHR" ? 0 : 2 }).format(p.currency == "KHR" ? p.amount : p.amount / 100)
const say = (message) => { $("error").textContent = message ? t(message) : "" }

async function api(method, path) {
  let r
  try { r = await fetch(S.base + path, { method, headers: { Accept: "application/json" } }) } catch { throw new Error("No connection, try again.") }
  const data = r.status == 204 ? null : await r.json().catch(() => ({}))
  if (!r.ok) throw new Error(data.error || "Something went wrong, try again.")
  return data
}

if (S.payment) pay(S.payment)
else list()

function pay(p) {
  $("amount").textContent = $("card_amount").textContent = money(p)
  $("until").textContent = new Date(p.expires_at).toLocaleTimeString(S.lang, { hour: "2-digit", minute: "2-digit" })
  const show = (now) => {
    p = now
    const text = p.status == "paid" ? ["Paid, thank you", "You can close this page."]
      : p.searching ? ["Looking for your payment", "This takes up to a few minutes. Do not pay again."]
      : p.status == "claimed" ? ["The shop is checking it", "Do not pay again. Show this page or the payment number to the shop."]
      : p.expired ? ["This code is too old", "Do not pay with it. Go back and open the payment again."] : null
    $("open").hidden = !!text
    $("state").hidden = !text
    $("state").className = p.status
    document.body.classList.toggle("done", !!text)
    if (text) [$("state").firstElementChild.textContent, $("state").lastElementChild.textContent] = text.map(t)
    if ($("back")) $("back").hidden = !text
  }
  show(p)
  $("claim").onclick = async () => {
    $("claim").disabled = true
    say("")
    try { show(await api("POST", `/${p.id}/claim`)) } catch (error) { say(error.message) }
    $("claim").disabled = false
  }
  // On a phone nobody can scan the own screen: open the bank app, or give it the picture.
  if (p.status == "open" && !p.expired && matchMedia("(pointer:coarse)").matches) {
    api("GET", `/${p.id}/bank`).then(({ url }) => { $("bank").hidden = !url; if (url) $("bank").href = url }).catch(() => {})
    $("aba").href = "abamobilebank://ababank.com?type=payway&qrcode=" + encodeURIComponent(S.code)
    $("aba").hidden = false
    const native = globalThis.Capacitor?.isNativePlatform?.() && Capacitor.Plugins.Share && Capacitor.Plugins.Filesystem
    const file = fetch($("keep").href).then((r) => r.ok ? r.blob() : Promise.reject()).then((b) => new File([b], $("keep").download, { type: "image/png" }))
    const send = async () => {
      say("")
      try {
        const picture = await file
        if (!native) return await navigator.share({ files: [picture] })
        const data = await new Promise((done) => { const r = new FileReader(); r.onload = () => done(r.result.split(",")[1]); r.readAsDataURL(picture) })
        const { uri } = await Capacitor.Plugins.Filesystem.writeFile({ path: picture.name, data, directory: "CACHE" })
        await Capacitor.Plugins.Share.share({ files: [uri] })
      } catch (error) { if (error?.name != "AbortError" && !/cancel/i.test(error?.message || "")) say("Save the picture, then choose it in the scanner of your bank app.") }
    }
    file.then((picture) => { $("send").hidden = !(native || navigator.canShare?.({ files: [picture] })) }).catch(() => {})
    $("send").onclick = send
    if (native) $("keep").onclick = (e) => { e.preventDefault(); send() } // the app has no downloads
  }
  const timer = setInterval(async () => {
    if (p.status == "paid" || p.expired && p.status == "open") return clearInterval(timer)
    if (document.hidden) return
    try { show(await api("GET", `/${p.id}/status`)); say("") } catch (error) { say(error.message) }
  }, 4000)
}

function list() {
  let status = "claimed", page = 1
  const make = (tag, text, name) => { const e = document.createElement(tag); if (text != null) e.textContent = text; if (name) e.className = name; return e }
  const names = { open: "Not paid", claimed: "To check", paid: "Paid" }
  const load = async () => {
    say("")
    const rows = await api("GET", "/admin/payments?" + new URLSearchParams({ status, page }))
    for (const b of $("tabs").children) b.setAttribute("aria-pressed", b.value == status)
    $("hint").hidden = status != "claimed" || !rows.length
    $("empty").hidden = rows.length > 0
    $("more").hidden = rows.length < 50
    $("rows").replaceChildren(...rows.map((p) => {
      const li = make("li"), what = make("span", p.title || p.ref), buttons = make("div")
      const when = new Date(p.paid_at || p.created_at).toLocaleString(S.lang, { dateStyle: "medium", timeStyle: "short" })
      what.append(make("small", [p.id.slice(0, 8), when, p.payer, status ? "" : t(names[p.status])].filter(Boolean).join(", ")))
      const act = (text, name, method, ask) => {
        const b = make("button", t(text), name)
        b.onclick = async () => {
          if (!confirm(t(ask) + "\n" + money(p) + ", " + p.id.slice(0, 8))) return
          b.disabled = true
          try { await api(method, "/admin/payments/" + p.id); await load() } catch (error) { say(error.message); b.disabled = false }
        }
        buttons.append(b)
      }
      if (p.status != "paid") {
        act("It is paid", "yes", "POST", "Is the money in your account?")
        act("Remove", "", "DELETE", "Remove this payment?")
      }
      li.append(make("strong", money(p)), what, buttons)
      return li
    }))
  }
  const go = () => load().catch((error) => say(error.message))
  for (const b of $("tabs").children) b.onclick = () => { status = b.value; page = 1; go() }
  $("more").onclick = () => { page++; go() }
  go()
}
