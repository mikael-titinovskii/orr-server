import { Keys } from "../keys/Keys";

/** Settings → Keys. Every settings leaf is its own page under the Settings nav
 *  group; this one claims keys and lists the account's claimed keys. Other
 *  subsections (for example Degradation) are their own components alongside it. */
export function Settings() {
  return (
    <div className="flex flex-col gap-8">
      <section>
        <h2 className="text-sm font-medium text-ink">Keys</h2>
        <div className="mt-3">
          <Keys />
        </div>
      </section>
    </div>
  );
}
