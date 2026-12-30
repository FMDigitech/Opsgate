const RECIPES = [
  ["Look only", "OpsGate-ReadOnly", "Read-only", "All hosts", "Hosts, Monitoring, Docker containers, Backups"],
  ["One team or customer", "OpsGate-Milan-ReadOnly", "Read-only", "Their folder", "Hosts, Monitoring"],
  ["Monitoring screen", "OpsGate-Monitoring", "Read-only", "All hosts", "Monitoring"],
  ["Technician", "OpsGate-Operators", "Operator", "The folders they manage", "Hosts, Monitoring, Docker containers, Backups"],
  ["Administrator", "OpsGate-Admins", "Admin", "No limits", "No limits"],
];

// How to create a group in Active Directory and what to give it.
export function GroupTutorial({ open }: { open: boolean }) {
  return (
    <details open={open} className="rounded-lg border p-3 text-sm">
      <summary className="cursor-pointer font-medium">How to create a group and what to give it</summary>
      <div className="mt-3 space-y-4">
        <ol className="list-decimal space-y-2 pl-5">
          <li>
            On the domain controller open <strong>Active Directory Users and Computers</strong>, right-click a folder
            and choose <strong>New → Group</strong>. Name it, for example, <code>OpsGate-ReadOnly</code>, with scope{" "}
            <strong>Global</strong> and type <strong>Security</strong>.
          </li>
          <li>
            Open the group, then <strong>Members → Add</strong>, and add the people. Or do both in PowerShell:
            <pre className="mt-2 overflow-x-auto rounded-md bg-muted p-2 font-mono text-xs">
              {`New-ADGroup -Name "OpsGate-ReadOnly" -GroupScope Global -GroupCategory Security
Add-ADGroupMember -Identity "OpsGate-ReadOnly" -Members mario.rossi`}
            </pre>
          </li>
          <li>
            Here, search <code>OpsGate</code>, click the group and choose its role. Under <strong>Can reach</strong>{" "}
            choose folders and sections, then <strong>Save</strong>.
          </li>
          <li>
            Open this window again and use <strong>Check a person</strong> to see what they would get.
          </li>
        </ol>
        <div className="overflow-x-auto">
          <table className="w-full min-w-[36rem] text-left text-xs">
            <thead className="text-muted-foreground">
              <tr>
                {["For", "Group name", "Role", "Host folders", "Sections"].map((h) => (
                  <th key={h} className="py-1 pr-3 font-medium">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {RECIPES.map((r) => (
                <tr key={r[1]} className="border-t align-top">
                  {r.map((cell, i) => (
                    <td key={i} className="py-1.5 pr-3">
                      {cell}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="text-xs text-muted-foreground">
          Read-only people with the Hosts section can also open and download files from those hosts. Leave Hosts out if
          they should only see graphs. Do not use Domain Users: it is a primary group and does not count here.
        </p>
      </div>
    </details>
  );
}
