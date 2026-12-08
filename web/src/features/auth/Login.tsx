import { useEffect, useState } from "react";
import { fetchAuthConfig } from "../../api/client";
import type { AuthConfig } from "../../api/types";
import { useSession } from "../../state/app";

/** Sign-in. The server's auth mode decides which door is shown: a password form,
 *  a Dex button, or both. The password form is always reachable — in Dex mode it
 *  is the operator's fallback for an account that also has a password. */
export function Login() {
  const { signIn } = useSession();
  const [auth, setAuth] = useState<AuthConfig | null>(null);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let stopped = false;
    fetchAuthConfig()
      .then((config) => {
        if (!stopped) setAuth(config);
      })
      .catch(() => {
        if (!stopped) setAuth({ type: "password", dexLoginUrl: "" });
      });
    return () => {
      stopped = true;
    };
  }, []);

  // The Dex callback sends the browser back with a short reason on failure.
  const authError = new URLSearchParams(window.location.search).get("auth_error");
  const dexMode = auth?.type === "dex";

  const submit = async () => {
    if (busy || !email.trim() || !password) return;
    setBusy(true);
    setFailed(false);
    try {
      await signIn(email.trim(), password);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex h-full items-center justify-center p-6">
      <div className="w-full max-w-sm rounded-xl border border-line bg-raised p-6">
        <h1 className="text-lg font-medium text-ink">orr</h1>
        <p className="mt-1 text-xs text-muted">
          Sign in to claim your API key. Requests from a key that is not claimed are refused.
        </p>

        {dexMode && (
          <>
            <button
              type="button"
              onClick={() => {
                if (auth.dexLoginUrl) window.location.href = auth.dexLoginUrl;
              }}
              className="mt-5 w-full rounded-md bg-accent px-3 py-2 text-sm font-medium text-surface"
            >
              Sign in with Dex
            </button>
            <p className="mt-3 text-center text-[11px] text-muted">or sign in with a password</p>
          </>
        )}

        <label className="mt-5 block text-xs text-muted">
          Email
          <input
            value={email}
            onChange={(event) => setEmail(event.target.value)}
            className="mt-1 w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm text-ink outline-none focus:border-accent"
          />
        </label>
        <label className="mt-3 block text-xs text-muted">
          Password
          <input
            type="password"
            value={password}
            onChange={(event) => setPassword(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") void submit();
            }}
            className="mt-1 w-full rounded-md border border-line bg-surface px-2 py-1.5 text-sm text-ink outline-none focus:border-accent"
          />
        </label>
        <button
          type="button"
          onClick={() => void submit()}
          disabled={busy || !email.trim() || !password}
          className="mt-4 w-full rounded-md bg-accent px-3 py-2 text-sm font-medium text-surface disabled:opacity-50"
        >
          {busy ? "Signing in…" : "Sign in"}
        </button>

        {(failed || authError) && (
          <p className="mt-3 text-xs text-danger">
            {failed ? "Could not sign in. Check your email and password." : authError}
          </p>
        )}
      </div>
    </div>
  );
}
