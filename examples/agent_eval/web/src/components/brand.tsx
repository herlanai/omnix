export function Mark() {
  return (
    <svg viewBox="0 0 40 40" fill="none" aria-hidden="true" className="mark">
      <path d="M2 15 38 3 12.5 21Z" fill="#31caa0" />
      <path d="M12.5 21 38 3 16 27.5l-3.5 5Z" fill="#087e68" />
      <path d="M12.5 32.5 16 24l7 3Z" fill="#044d48" />
      <path d="M16 24 38 3 29 34Z" fill="#00a680" />
    </svg>
  )
}

export function Flight() {
  return (
    <svg className="flight" viewBox="0 0 352 150" fill="none" aria-hidden="true">
      <defs>
        <pattern id="specks" width="11" height="11" patternUnits="userSpaceOnUse">
          <circle cx="5" cy="5" r="1.05" fill="#8bbeb2" />
        </pattern>
        <radialGradient id="fade">
          <stop offset=".1" stopColor="white" stopOpacity=".6" />
          <stop offset="1" stopColor="white" stopOpacity="0" />
        </radialGradient>
        <mask id="dots"><rect width="352" height="150" fill="url(#fade)" /></mask>
        <linearGradient id="wing" x1="116" y1="50" x2="244" y2="21" gradientUnits="userSpaceOnUse">
          <stop stopColor="#9eeed6" /><stop offset=".52" stopColor="#55dcbb" /><stop offset="1" stopColor="#14b18c" />
        </linearGradient>
        <linearGradient id="fold" x1="149" y1="72" x2="206" y2="82" gradientUnits="userSpaceOnUse">
          <stop stopColor="#0a9075" /><stop offset="1" stopColor="#006856" />
        </linearGradient>
        <linearGradient id="plane" x1="225" y1="28" x2="170" y2="116" gradientUnits="userSpaceOnUse">
          <stop stopColor="#64edc6" /><stop offset=".5" stopColor="#23c99d" /><stop offset="1" stopColor="#009678" />
        </linearGradient>
        <path id="star" d="M0-9Q1-1 8 0 1 1 0 9Q-1 1-8 0-1-1 0-9Z" />
      </defs>
      <rect width="352" height="150" fill="url(#specks)" mask="url(#dots)" />
      <path d="M18 109c25 12 73 8 79-9 5-16-21-20-24-4-4 22 41 34 71-1" stroke="#65c8ae" strokeLinecap="round" strokeWidth="1.7" strokeDasharray="4 6" />
      <path d="m112 56 125-36-84 56Z" fill="url(#wing)" />
      <path d="m153 76 84-56-71 64-12 28Z" fill="url(#fold)" />
      <path d="m154 112 12-28 17 11Z" fill="#065b50" />
      <path d="m166 84 71-64-33 95Z" fill="url(#plane)" />
      <path d="m166 84 71-64-37 37Z" fill="#97f4dc" />
      <path d="M112 56 237 20l-101 40Z" fill="#b5f5df" opacity=".45" />
      <path d="m231 92 29-13m-33 25 13-6M126 74l-16 6" stroke="#8cdcc7" strokeLinecap="round" strokeWidth="1.8" />
      <use href="#star" transform="translate(264 59) scale(1.15)" fill="#f5b945" />
      <use href="#star" transform="translate(96 38) scale(.8)" fill="#23b38f" />
      <use href="#star" transform="translate(247 112) scale(.65)" fill="#50c5aa" />
      <circle cx="137" cy="26" r="2.8" fill="#f9c863" />
      <circle cx="280" cy="93" r="2.5" fill="#8be4ce" />
    </svg>
  )
}
