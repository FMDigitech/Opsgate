import Link from "next/link";
import { ArrowLeft } from "lucide-react";
import { Brand } from "@/components/brand";
import { Button } from "@/components/ui/button";

export default function NotFound() {
  return (
    <main className="mx-auto flex min-h-dvh max-w-lg flex-col justify-center px-6 py-10">
      <Brand />
      <div className="mt-8 border-t pt-8">
        <p className="font-mono text-lg text-primary">404</p>
        <h1 className="mt-2">Page not found</h1>
        <p className="mt-3 text-muted-foreground">Check the address or return to your server overview.</p>
        <Button className="mt-6" asChild>
          <Link href="/overview/">
            <ArrowLeft /> Back to Overview
          </Link>
        </Button>
      </div>
    </main>
  );
}
