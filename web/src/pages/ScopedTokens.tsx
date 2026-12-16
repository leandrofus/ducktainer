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

const SCOPE_INFO: Record<string, () => string> = {
  'containers:read': () => t('List and inspect containers, stats and processes'),
  'containers:lifecycle': () => t('Start, stop, restart, pause and resume'),
  'containers:logs': () => t('Read container logs'),
  'containers:recreate': () => t('Recreate a container, for example to update its image'),
  'containers:delete': () => t('Delete containers'),
  'containers:exec': () => t('Open a shell inside containers'),
  'files:read': () => t('Browse and download container files'),
  'files:write': () => t('Upload or change container files'),
  'config:write': () => t('Create, edit, rename and duplicate containers'),
  'resources:read': () => t('List images, networks, volumes, stacks and services'),
}

const PRESETS: { label: () => string; scopes: string[] }[] = [
  { label: () => t('Read only'), scopes: ['containers:read', 'containers:logs', 'resources:read'] },
  { label: () => t('Operator'), scopes: ['containers:read', 'containers:logs', 'containers:lifecycle'] },
  { label: () => t('Deployer'), scopes: ['containers:read', 'containers:logs', 'containers:lifecycle', 'containers:recreate'] },
]

// one value per line (commas are accepted too)
const lines = (v: string) => v.split(/[\n,]/).map((x) => x.trim()).filter(Boolean)

const EXPIRY = [30, 90, 365, 0]

export function ScopedTokens() {
  const res = useResource<TokenList>('/settings/tokens')
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const [desc, setDesc] = useState('')
  const [scopes, setScopes] = useState<string[]>(['containers:read'])
  const [eps, setEps] = useState('')
  const [cts, setCts] = useState('')
  const [days, setDays] = useState(30)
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
    setDays(30)
  }
  const create = async () => {
    setBusy(true)
    try {
      const d = days
      const r = await api.post('/settings/tokens', {
        name,
        description: desc,
        scopes,
        endpoints: lines(eps),
        containers: lines(cts),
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
        <div className="tok-form">
          <div className="grid-2">
            <label className="field">
              <span>{t('Name')}</span>
              <input autoFocus placeholder="grafana, ci-deploy…" value={name} onChange={(e) => setName(e.target.value)} />
            </label>
            <label className="field">
              <span>{t('Expires')}</span>
              <select value={days} onChange={(e) => setDays(Number(e.target.value))}>
                {EXPIRY.map((d) => (
                  <option key={d} value={d}>{d === 0 ? t('Never') : t('In {0} days', d)}</option>
                ))}
              </select>
            </label>
          </div>
          <label className="field">
            <span>{t('Description (optional)')}</span>
            <input placeholder={t('What is it for, who uses it')} value={desc} onChange={(e) => setDesc(e.target.value)} />
          </label>

          <div className="field">
            <span>{t('Permissions')}</span>
            <div className="row gap tok-presets">
              {PRESETS.map((p) => (
                <button key={p.scopes.join()} type="button" className="btn btn-sm" onClick={() => setScopes(p.scopes)}>{p.label()}</button>
              ))}
              <button type="button" className="btn btn-sm" onClick={() => setScopes([])}>{t('Clear')}</button>
            </div>
            <div className="tok-scopes">
              {res.data.scopes.map((s) => (
                <label key={s} className={`tok-scope${scopes.includes(s) ? ' on' : ''}${RISKY.has(s) ? ' risky' : ''}`}>
                  <input type="checkbox" checked={scopes.includes(s)} onChange={(e) => setScopes(e.target.checked ? [...scopes, s] : scopes.filter((x) => x !== s))} />
                  <span className="tok-scope-text">
                    <span className="mono tok-scope-name">{s} {RISKY.has(s) && <Tag tone="warn">{t('powerful')}</Tag>}</span>
                    <span className="help">{SCOPE_INFO[s]?.()}</span>
                  </span>
                </label>
              ))}
            </div>
          </div>

          <div className="grid-2">
            <label className="field">
              <span>{t('Hosts')}</span>
              <textarea rows={3} className="mono" placeholder={t('One host per line. Empty = all hosts.')} value={eps} onChange={(e) => setEps(e.target.value)} />
            </label>
            <label className="field">
              <span>{t('Containers')}</span>
              <textarea rows={3} className="mono" placeholder={'web-*\nlabel:team=a\n' + t('One per line. Empty = all containers.')} value={cts} onChange={(e) => setCts(e.target.value)} />
            </label>
          </div>
          <p className="help">{t('Containers accept name patterns (web-*) or labels (label:key=value).')}</p>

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
          <div key={k.id} className="tok-row">
            <div className="tok-main">
              <div className="row gap">
                <strong>{k.name}</strong>
                {expired && <Tag tone="bad">{t('Expired')}</Tag>}
                <span className="muted small">{k.expires ? `${t('Expires')} ${new Date(k.expires * 1000).toLocaleDateString()}` : t('Never expires')}</span>
              </div>
              {k.description && <div className="muted small">{k.description}</div>}
              <div className="tok-tags">
                {k.scopes.map((sc) => <Tag key={sc} tone={RISKY.has(sc) ? 'warn' : undefined}>{sc}</Tag>)}
              </div>
              {(k.endpoints?.length || k.containers?.length) ? (
                <div className="muted small mono">
                  {[k.endpoints?.length ? `${t('Hosts')}: ${k.endpoints.join(', ')}` : '', k.containers?.length ? `${t('Containers')}: ${k.containers.join(', ')}` : ''].filter(Boolean).join('  ·  ')}
                </div>
              ) : null}
            </div>
            <div className="row gap">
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
          </div>
        )
      })}
    </div>
  )
}
