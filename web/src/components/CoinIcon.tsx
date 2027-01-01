// Coin logo (colored SVG) with 2-letter monogram fallback for coins without logos.

const COIN_LOGOS: Readonly<Record<string, string>> = {
  BTC: '/logos/BTC.svg',
  ETH: '/logos/ETH.svg',
  SOL: '/logos/SOL.svg',
  XRP: '/logos/XRP.svg',
  DOGE: '/logos/DOGE.svg',
  ZEC: '/logos/ZEC.svg',
  SUI: '/logos/SUI.svg',
  BNB: '/logos/BNB.svg',
  LINK: '/logos/LINK.svg',
  AVAX: '/logos/AVAX.svg',
};

export type CoinIconSize = 20 | 24 | 28 | 32 | 52;

interface CoinIconProps {
  sym: string;
  size: CoinIconSize;
}

export function CoinIcon({ sym, size }: CoinIconProps) {
  const clean = sym.replace(/USDT$/i, '').toUpperCase();
  const mono = clean.slice(0, 2);
  const src = COIN_LOGOS[clean];

  return (
    <span aria-hidden="true" class={`tk-coin-icon tk-coin-${size}`}>
      {mono}
      {src ? <img src={src} alt="" /> : null}
    </span>
  );
}
