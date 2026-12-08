// Display helpers for a signed-in user, shared by the sidebar and any surface
// that needs a person's name. Pure.

/** The name to show. The mock sign-in only knows an address, so a user whose
 *  stored name is the address gets a readable one derived from its local part. */
export function displayName(user: { name: string; email: string }): string {
  if (user.name && user.name !== user.email) return user.name;
  const local = user.email.split("@")[0] ?? user.email;
  return local
    .split(/[._-]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

/** One or two initials for an avatar from a display name. */
export function initials(name: string): string {
  const parts = name.split(/\s+/).filter(Boolean);
  if (parts.length === 0) return "?";
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
}
