import { useState } from 'react'

import {
  Button,
  ConfirmDialog,
  CopyableSecret,
  Dialog,
  DialogActions,
  DialogContent,
  useConfirm,
  useHeld,
} from '@/components/ui'
import {
  useDeleteOdometerFeed,
  useOdometerFeed,
  useReplaceOdometerFeed,
  type OdometerFeed,
  type RejectedReading,
} from '@/lib/clients/connections'
import type { AccountWithBalances } from '@/lib/transactions/types'
import { formatTimestamp } from '@agentifi/core/format'

function feedStatus(feed: OdometerFeed | undefined): string {
  if (!feed?.active) {
    return 'Lets a device on your network, such as Home Assistant, send exact readings.'
  }
  if (feed.last_used_at === null) return 'Nothing received yet.'
  return `Last heard from ${formatTimestamp(feed.last_used_at)}.`
}

function rejectedText({ value, unit, reason, at }: RejectedReading): string {
  const sent = value === '' ? 'a reading' : `${value} ${unit}`.trim()
  return `Refused ${sent} on ${formatTimestamp(at)}: ${reason}.`
}

/** A vehicle's feed token: made, replaced and removed here. */
export function OdometerFeedRow({ account }: { account: AccountWithBalances }) {
  const feed = useOdometerFeed(account.id)
  const create = useReplaceOdometerFeed(account.id)
  const [minted, setMinted] = useState<string | null>(null)
  const replace = useConfirm<void, { token: string }>(create, {
    onSuccess: ({ token }) => setMinted(token),
  })
  const remove = useConfirm<void>(useDeleteOdometerFeed(account.id))
  const held = useHeld(minted)
  const active = feed.data?.active ?? false

  return (
    <div className="setting-row">
      <div className="setting-row__text">
        <p className="setting-row__label">Odometer feed</p>
        <p className="hint">{feedStatus(feed.data)}</p>
        {feed.data?.rejected ? (
          <p className="hint">{rejectedText(feed.data.rejected)}</p>
        ) : null}
      </div>
      <div className="setting-row__actions">
        {active ? (
          <>
            <Button onClick={() => remove.ask()}>Remove</Button>
            <Button onClick={() => replace.ask()}>Replace token</Button>
          </>
        ) : (
          <Button
            disabled={!feed.isSuccess || create.isPending}
            onClick={() => create.mutate(undefined, { onSuccess: ({ token }) => setMinted(token) })}
          >
            Create token
          </Button>
        )}
      </div>

      <ConfirmDialog
        {...replace.dialog}
        title={`Replace the odometer token for ${account.name}?`}
        confirmLabel="Replace token"
      >
        <p>Whatever sends readings with the current one stops working until it has the new one.</p>
      </ConfirmDialog>
      <ConfirmDialog
        {...remove.dialog}
        title={`Remove the odometer token for ${account.name}?`}
        confirmLabel="Remove"
      >
        <p>Readings sent with it are refused. The last reading stays.</p>
      </ConfirmDialog>

      <Dialog
        open={minted !== null}
        onOpenChange={(next) => {
          if (!next) setMinted(null)
        }}
      >
        {held !== null ? (
          <DialogContent
            title="Copy this token now"
            description="Shown only once. It can set this odometer and nothing else, from your network only."
            footer={
              <DialogActions cancel={false}>
                <Button variant="primary" onClick={() => setMinted(null)}>
                  Done
                </Button>
              </DialogActions>
            }
          >
            <CopyableSecret value={held} />
            <p className="hint">
              POST to {`${window.location.origin}/api/odometer`} with the header{' '}
              <code>Authorization: Bearer</code> and the token, and the body{' '}
              <code>{'{"value": 50000, "unit": "km"}'}</code>. The unit is km or mi.
            </p>
          </DialogContent>
        ) : null}
      </Dialog>
    </div>
  )
}
