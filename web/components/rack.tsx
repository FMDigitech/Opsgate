import { useId } from "react";

// A rack unit in three orthographic planes. Dimensions are shared by the login and first-run views.
// bare = only the machine, cut to its edges, for a drawing that brings its own cables.
export function Rack({ className, bare }: { className?: string; bare?: boolean }) {
  const id = useId();
  const url = (key: string) => `url(#${id}-${key})`;
  return (
    <svg viewBox={bare ? "74 74 572 612" : "0 0 720 680"} className={className} aria-hidden="true" fill="none" strokeLinejoin="round">
      <defs>
        <pattern id={`${id}-mesh`} width="6" height="6" patternUnits="userSpaceOnUse">
          <circle cx="1" cy="1" r="1" fill="#060708" />
          <circle cx="4" cy="4" r="1" fill="#060708" />
        </pattern>
        <pattern id={`${id}-vents`} width="6" height="40" patternUnits="userSpaceOnUse">
          <path d="M2 4v30" stroke="#131416" strokeWidth="2.5" strokeLinecap="round" />
        </pattern>
        <pattern id={`${id}-fins`} width="9" height="24" patternUnits="userSpaceOnUse">
          <path d="M2 3v18" stroke="#121315" strokeWidth="3" strokeLinecap="round" />
          <path d="M4 3v18" stroke="white" opacity=".12" />
        </pattern>
        <g id={`${id}-tray`} stroke="#070809">
          <rect width="44" height="41" rx="3" fill="#191a1d" />
          <path d="M3 39V3h38" stroke="#67686b" />
          <rect x="5" y="5" width="34" height="20" fill={url("mesh")} />
          <rect x="5" y="28" width="34" height="9" rx="1" fill="#34363a" />
          <path d="M8 32h12" stroke="#8d8e91" strokeWidth="2" />
          <path d="M32 32h4" stroke="#ff9a54" strokeWidth="3" />
        </g>
      </defs>
      {!bare && (
        <>
          <g stroke="#606267" strokeWidth="1">
            <path
              opacity=".5"
              strokeDasharray="4 6"
              d="M20 408l360 180 320-160M20 190l320-160 360 180M78 168v312M642 169v336M378 305v359"
            />
            <path opacity=".4" d="M20 453l358 179 322-161M18 245l360 180 322-161M18 349l360 180 322-161" />
            <path d="M24 185v10m-5-5h10m666 20v10m-5-5h10M375 631v10m-5-5h10M24 453v10m-5-5h10M695 468v10m-5-5h10" />
          </g>
          <g stroke="#ff9a54" strokeWidth="2">
            {[0, 9, 18].map((dy) => (
              <path
                key={dy}
                transform={`translate(0 ${dy})`}
                d="M64 638l111-55q10-5 0-10l-56-28q-10-5 0-10l160-80M661 46l-94 47q-10 5 0 10l39 20q10 5 0 10l-102 51"
              />
            ))}
          </g>
        </>
      )}
      {[2, 1, 0].map((level) => {
        const accent = level === 1;
        const line = accent ? "#ffb885" : "#82858b";
        return (
          <g key={level} transform={`translate(78 ${210 + level * 104})`}>
            <g transform="matrix(1 .5 1 -.5 0 0)">
              <rect width="300" height="264" fill={level === 0 ? "#383a3f" : "#24262a"} stroke={line} />
              <rect x="10" y="10" width="280" height="244" stroke="#777b82" strokeWidth=".7" />
              {[16, 284].map((x) => [16, 248].map((y) => <circle key={x + y} cx={x} cy={y} r="2" fill="#151619" />))}
              {[48, 80, 112, 144, 176].map((y) => (
                <g key={y} transform={`translate(35 ${y})`}>
                  <rect width="54" height="24" fill={url("fins")} />
                  <rect x="172" width="54" height="24" fill={url("fins")} />
                </g>
              ))}
              <g transform="translate(121 161) scale(1.8 -1.8)" fill="#a9abb0">
                <path d="M2 28V8L16 1l14 7v20l-5 2V11l-9-4.5L7 11v19z" />
                <path d="M10 28V13l6-3 6 3v15l-4.5 2V16L16 15.25 14.5 16v14z" />
              </g>
              <path d="M30 226h240M30 230h240" stroke="#191a1c" />
            </g>
            <g transform="matrix(1 -.5 0 1 300 150)">
              <rect
                width="264"
                height="60"
                fill={accent ? "#c1632d" : "#202125"}
                stroke={accent ? "#ff954f" : "#62656b"}
              />
              <rect x="12" y="8" width="240" height="44" stroke="#121316" opacity=".6" />
              <rect x="25" y="16" width="94" height="28" fill={url("mesh")} />
              <rect x="159" y="16" width="80" height="28" fill={url("mesh")} />
              <path d="M130 30h18" stroke="#08090b" strokeWidth="5" />
              <path d="M130 30h18" stroke="#6b6d72" />
            </g>
            <g transform="matrix(1 .5 0 1 0 0)">
              <rect width="300" height="60" fill={accent ? "#ff984f" : "#44464b"} stroke={line} />
              <path d="M1 2H299M1 56H299" stroke={accent ? "#ffd0ac" : "#686a70"} />
              <rect x="8" y="8" width="24" height="44" rx="2" fill="#151618" />
              {[16, 24, 32].map((y) => (
                <path key={y} d={`M14 ${y}h12`} stroke={y === 32 ? "#62656b" : "#ff9a54"} strokeWidth="3" />
              ))}
              <circle cx="20" cy="43" r="3" stroke="#b6bac1" />
              {[41, 88, 135, 182].map((x) => (
                <use key={x} x={x} y="9" href={`#${id}-tray`} />
              ))}
              <rect x="234" y="9" width="40" height="40" fill={url("vents")} transform="translate(0 8) scale(1 .8)" />
              <path d="M281 10h10v40h-10z" fill="#111214" stroke="#6b6d70" />
              <path d="M286 16v28" stroke="#424448" strokeWidth="3" />
            </g>
          </g>
        );
      })}
    </svg>
  );
}
