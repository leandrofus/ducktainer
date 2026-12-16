import { useState } from 'react'
import { KeyRound, ClipboardCopy, Plus, RefreshCw, X } from 'lucide-react'
import { api } from '../lib/api'
import { useResource } from '../lib/store'
import { copy } from '../lib/format'
import { Spinner, Tag } from '../ui/common'
import { confirm, toast } from '../ui/overlays'
import { t } from '../i18n'

interface ApiToken {
  id: string
  name: string
  description?: string
  scopes: string[]
  endpoints?: string[]
  containers?: string[]
  created: number
  expires?: number
}
interface TokenList {
  tokens: ApiToken[]
  scopes: string[]
}

// never part of a token unless ticked on purpose
const RISKY = new Set(['containers:exec', 'containers:delete', 'files:write', 'config:write'])

const list = (v: string) => v.split(',').map((x) => x.trim()).filter(Boolean)

export function ScopedTokens() {
  const res = useResource<TokenList>('/settings/tokens')
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [desc, setDesc] = useState('')
  const [scopes, setScopes] = useState<string[]>(['containers:read'])
  const [eps, setEps] = useState('')
  const [cts, setCts] = useState('')
  const [days, setDays] = useState('')
  const [shown, setShown] = useState('')
  const [busy, setBusy] = useState(false)

  if (!res.data) return <Spinner />
  const reset = () => {
    setAdding(false)
    setName('')
    setDesc('')
    setScopes(['containers:read'])
    setEps('')
    setCts('')
    setDays('')
  }
  const create = async () => {
    setBusy(true)
    try {
      const d = Number(days)
      const r = await api.post('/settings/tokens', {
        name,
        description: desc,
        scopes,
        endpoints: list(eps),
        containers: list(cts),
        expires: d > 0 ? Math.floor(Date.now() / 1000) + d * 86400 : 0,
      })
      setShown(r.token)
      reset()
      res.reload()
    } catch (e) {
      toast.err(e)
    } finally {
      setBusy(false)
    }
  }
  const tokens = res.data.tokens

  return (
    <div className="acc-block">
      <div className="row gap">
        <h4 className="grow"><KeyRound size={15} /> {t('Scoped API tokens')}</h4>
        <button className="btn btn-primary btn-sm" onClick={() => setAdding(!adding)}><Plus size={14} /> {t('New token')}</button>
      </div>
      <p className="help">{t('Named tokens limited to the actions, hosts and containers you choose. Only the hash is stored and every use is recorded in the audit log.')}</p>
      {shown && (
        <div>
          <div className="token-box mono">
            <span className="ellipsis">{shown}</span>
            <button className="icon-btn" onClick={() => copy(shown)}><ClipboardCopy size={14} /></button>
          </div>
          <p className="help">{t('Copy it now: it will not be shown again.')}</p>
        </div>
      )}
      {adding && (
        <div className="col gap">
          <input placeholder={t('Name')} value={name} onChange={(e) => setName(e.target.value)} />
          <input placeholder={t('Description (optional)')} value={desc} onChange={(e) => setDesc(e.target.value)} />
          <div className="col">
            {res.data.scopes.map((s) => (
              <label key={s} className="row gap">
                <input type="checkbox" checked={scopes.includes(s)} onChange={(e) => setScopes(e.target.checked ? [...scopes, s] : scopes.filter((x) => x !== s))} />
                <span className="mono">{s}</span>
                {RISKY.has(s) && <Tag tone="warn">{t('powerful')}</Tag>}
              </label>
            ))}
          </div>
          <input placeholder={t('Hosts (comma-separated, empty = all)')} value={eps} onChange={(e) => setEps(e.target.value)} />
          <input placeholder={t('Containers: name globs or label:key=value (empty = all)')} value={cts} onChange={(e) => setCts(e.target.value)} />
          <input type="number" min={0} placeholder={t('Expires in days (empty = never)')} value={days} onChange={(e) => setDays(e.target.value)} />
          <div className="row gap">
            <button className="btn btn-primary btn-sm" disabled={busy || !name.trim() || scopes.length === 0} onClick={create}>{t('Create token')}</button>
            <button className="btn btn-sm" onClick={reset}>{t('Cancel')}</button>
          </div>
        </div>
      )}
      {tokens.length === 0 && !adding && <p className="help">{t('No scoped tokens yet.')}</p>}
      {tokens.map((k) => {
        const expired = !!k.expires && k.expires * 1000 < Date.now()
        return (
          <div key={k.id} className="row gap">
            <div className="grow">
              <strong>{k.name}</strong> {expired && <Tag tone="bad">{t('Expired')}</Tag>}
              {k.description && <div className="muted small">{k.description}</div>}
              <div className="muted small mono">{k.scopes.join(', ')}</div>
              <div className="muted small">
                {[k.endpoints?.length ? `${t('Hosts')}: ${k.endpoints.join(', ')}` : '', k.containers?.length ? `${t('Containers')}: ${k.containers.join(', ')}` : '', k.expires ? `${t('Expires')}: ${new Date(k.expires * 1000).toLocaleDateString()}` : t('Never expires')].filter(Boolean).join(' · ')}
              </div>
            </div>
            <button
              className="btn btn-sm"
              onClick={async () => {
                if (!(await confirm({ title: t('Rotate token'), body: t('Clients using the current value of this token will need the new one.'), danger: true, confirm: t('Rotate') }))) return
                try {
                  setShown((await api.post(`/settings/tokens/${k.id}/rotate`)).token)
                } catch (e) {
                  toast.err(e)
                }
              }}
            >
              <RefreshCw size={14} /> {t('Rotate')}
            </button>
            <button
              className="btn btn-danger-ghost btn-sm"
              onClick={async () => {
                if (!(await confirm({ title: t('Revoke token'), body: t('Clients using this token will lose access immediately.'), danger: true, confirm: t('Revoke') }))) return
                try {
                  await api.del(`/settings/tokens/${k.id}`)
                  res.reload()
                } catch (e) {
                  toast.err(e)
                }
              }}
            >
              <X size={14} /> {t('Revoke')}
            </button>
          </div>
        )
      })}
    </div>
  )
}
