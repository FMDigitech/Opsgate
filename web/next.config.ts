import type { NextConfig } from "next";

// Export statico: il binario Go serve web/out, quindi in produzione non c'è un server Node.
const nextConfig: NextConfig = {
  output: "export",
  trailingSlash: true,
  images: { unoptimized: true },
};

export default nextConfig;
