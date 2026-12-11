// Supabase Auth for AUTH_MODE=supabase. Only the auth client is used (no database access from the browser):
// it signs the user in and keeps a fresh access token, which the control plane verifies against the project's
// signing keys and maps to an invited DroidFleet user. Loaded on demand so other modes never download it.
import type { GoTrueClient, Session } from '@supabase/auth-js'

export interface SupabaseConfig {
  url: string
  key: string // publishable key: public by design
}

export interface SupabaseAuth {
  // session returns the current session after any sign-in redirect in the URL has been completed.
  session(): Promise<Session | null>
  onToken(fn: (token: string | null) => void): void
  signInWithPassword(email: string, password: string): Promise<string>
  sendLink(email: string, redirectTo: string): Promise<void>
  signOut(): Promise<void>
}

export class SupabaseAuthError extends Error {}

export async function createSupabaseAuth(cfg: SupabaseConfig, factory?: (cfg: SupabaseConfig) => Promise<GoTrueClient>): Promise<SupabaseAuth> {
  const client = await (factory ?? defaultClient)(cfg)
  return {
    async session() {
      await client.initialize()
      const { data, error } = await client.getSession()
      if (error) throw new SupabaseAuthError(error.message)
      return data.session
    },
    onToken(fn) {
      // Called on sign-in, sign-out and every automatic refresh. Must not call back into the client.
      client.onAuthStateChange((_event, session) => fn(session?.access_token ?? null))
    },
    async signInWithPassword(email, password) {
      const { data, error } = await client.signInWithPassword({ email, password })
      if (error || !data.session) throw new SupabaseAuthError(error?.message ?? 'Sign-in failed')
      return data.session.access_token
    },
    async sendLink(email, redirectTo) {
      // A link to a new address creates a Supabase account, which grants nothing on its own: access needs an
      // invitation in DroidFleet, matched by this confirmed address.
      const { error } = await client.signInWithOtp({ email, options: { emailRedirectTo: redirectTo, shouldCreateUser: true } })
      if (error) throw new SupabaseAuthError(error.message)
    },
    async signOut() {
      await client.signOut({ scope: 'local' })
    },
  }
}

async function defaultClient(cfg: SupabaseConfig): Promise<GoTrueClient> {
  const { AuthClient } = await import('@supabase/auth-js')
  return new AuthClient({
    url: `${cfg.url.replace(/\/+$/, '')}/auth/v1`,
    headers: { apikey: cfg.key },
    storageKey: 'df.supabase.auth',
    flowType: 'pkce', // the link carries a one-time code, not tokens in the URL
    detectSessionInUrl: true,
    autoRefreshToken: true,
    persistSession: true,
  })
}
