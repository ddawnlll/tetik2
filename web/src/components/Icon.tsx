// Shared look for Lucide icons. Icons are decorative; the control next to them carries the name.

import type { LucideIcon } from 'lucide-preact';

export function Icon({ as: Glyph, size = 18 }: { as: LucideIcon; size?: number }) {
  return <Glyph class="tk-ico" size={size} strokeWidth={1.75} aria-hidden="true" />;
}
