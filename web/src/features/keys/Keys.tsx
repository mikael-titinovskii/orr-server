import { useState } from "react";
import { claimKey, revokeKey as revokeKeyRequest } from "../../api/client";
import { useKeys } from "../../state/app";
import { group } from "../../lib/format";
import { KEY_COLORS, KEY_DOT, keyColor, type KeyColor } from "../../lib/keyColors";
import type { KeyInfo } from "../../api/types";

/** Settings → Keys. A person claims a key by pasting it once; requests from an
 *  unclaimed key are refused by the proxy with 403. The raw key is only used to
 *  derive its hash and is never kept. */
export function Keys() {
  const { keys, renameKey, reloadKeys, keysError } = useKeys();

  const revoke = (id: string) => {
    if (!window.confirm("Revoke this key? Requests with it will be refused until it is claimed again.")) return;
    void revokeKeyRequest(id).then(reloadKeys).catch(() => undefined);
  };

  return (
    <div className="flex max-w-3xl flex-col gap-6">
      <ClaimForm onClaimed={reloadKeys} />

      <section>
        <h2 className="text-sm font-medium text-ink">Your keys</h2>
        <p className="mt-1 text-[11px] text-muted">
          Requests from a key that is not claimed here are rejected with 403.
        </p>
        {keys.length === 0 ? (
          <p className="mt-3 text-sm text-muted">
            {keysError ? "The API is unreachable." : "No keys claimed yet."}
          </p>
        ) : (
          <KeyTable keys={keys} onRename={renameKey} onRevoke={revoke} />
        )}
      </section>
    </div>
  );
}

function ClaimForm({ onClaimed }: { onClaimed: () => void }) {
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    const trimmed = key.trim();
    if (trimmed === "") return;
    setBusy(true);
    setMessage(null);
    setFailed(null);
    try {
      await claimKey(trimmed, name.trim());
      setKey("");
      setName("");
      setMessage("Key claimed.");
      onClaimed();
    } catch (error) {
      const text = error instanceof Error ? error.message : "";
      setFailed(text.includes("409") ? "That key is already claimed." : "Could not claim that key.");
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={(event) => void submit(event)} className="flex flex-col gap-3 rounded-lg border border-line bg-raised p-4">
      <label className="text-xs text-muted">
        API key
        <input
          type="password"
          value={key}
          onChange={(event) => setKey(event.target.value)}
          placeholder="sk-or-v1-…"
          autoComplete="off"
          className="mt-1 w-full rounded-md border border-line bg-surface px-2 py-1.5 font-mono text-sm text-ink outline-none placeholder:text-muted focus:border-accent"
        />
      </label>
      <label className="text-xs text-muted">
        Name (optional)
        <input
          value={name}
          onChange={(event) => setName(event.target.value)}
          placeholder="work laptop"
          className="mt-1 w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm text-ink outline-none placeholder:text-muted focus:border-accent"
        />
      </label>
      <div className="flex items-center gap-3">
        <button
          type="submit"
          disabled={busy || key.trim() === ""}
          className="rounded-md bg-accent px-3 py-1.5 text-sm font-medium text-surface disabled:opacity-50"
        >
          {busy ? "Claiming…" : "Claim key"}
        </button>
        {message && <span className="text-xs text-muted">{message}</span>}
        {failed && <span className="text-xs text-danger">{failed}</span>}
      </div>
    </form>
  );
}

function KeyTable({
  keys,
  onRename,
  onRevoke,
}: {
  keys: KeyInfo[];
  onRename: (id: string, name: string, color: string) => void;
  onRevoke?: (id: string) => void;
}) {
  return (
    <div className="mt-3 overflow-hidden rounded-lg border border-line">
      <table className="w-full table-fixed border-collapse text-sm">
        <colgroup>
          <col className="w-40" />
          <col className="w-40" />
          <col />
          <col className="w-28" />
        </colgroup>
        <thead>
          <tr className="border-b border-line bg-raised text-xs text-muted">
            <th className="px-3 py-2 text-left font-normal">Color</th>
            <th className="px-3 py-2 text-left font-normal">Key</th>
            <th className="px-3 py-2 text-left font-normal">Name</th>
            <th className="px-3 py-2 text-right font-normal">Requests</th>
          </tr>
        </thead>
        <tbody>
          {keys.map((key) => (
            <tr key={key.id} className="hover:bg-line">
              <td className="px-3 py-2 text-left">
                <ColorPicker value={keyColor(key)} onChange={(color) => onRename(key.id, key.name, color)} />
              </td>
              <td className="px-3 py-2 text-left font-mono text-xs font-medium text-ink">#{key.short}</td>
              <td className="px-3 py-2 text-left">
                <div className="flex items-center gap-2">
                  <NameInput
                    id={key.id}
                    name={key.name}
                    onCommit={(name) => onRename(key.id, name, keyColor(key))}
                  />
                  {onRevoke && (
                    <button
                      type="button"
                      onClick={() => onRevoke(key.id)}
                      className="shrink-0 text-xs text-danger hover:underline"
                    >
                      revoke
                    </button>
                  )}
                </div>
              </td>
              <td className="px-3 py-2 text-right tabular-nums text-muted">{group(key.requests)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The palette per key: one swatch per colour, the key's current one ringed. A
 *  click stores that colour with the key, so the picker, the Log and every other
 *  browser agree on it. */
function ColorPicker({ value, onChange }: { value: KeyColor; onChange: (color: KeyColor) => void }) {
  return (
    <div className="flex items-center gap-1" role="group" aria-label="Key colour">
      {KEY_COLORS.map((color) => (
        <button
          key={color}
          type="button"
          aria-label={color}
          aria-pressed={color === value}
          title={color}
          onClick={() => onChange(color)}
          className={`h-3 w-3 rounded-full ${KEY_DOT[color]} ${
            color === value ? "ring-2 ring-ink" : "ring-2 ring-transparent hover:ring-ink/40"
          }`}
        />
      ))}
    </div>
  );
}

function NameInput({ id, name, onCommit }: { id: string; name: string; onCommit: (name: string) => void }) {
  const [draft, setDraft] = useState(name);
  const [nameAtRender, setNameAtRender] = useState(name);

  // A poll can bring a name set elsewhere, so the draft follows the stored value
  // until the field is being edited. Adjusting state during render reacts to the
  // changed input without an extra paint.
  if (nameAtRender !== name) {
    setNameAtRender(name);
    setDraft(name);
  }

  const commit = () => {
    if (draft !== name) onCommit(draft);
  };

  return (
    <input
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => {
        if (event.key === "Enter") event.currentTarget.blur();
      }}
      placeholder="Unnamed"
      aria-label={`Name for ${id}`}
      className="w-full max-w-64 rounded-md border border-line bg-surface px-2 py-1.5 text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
    />
  );
}
