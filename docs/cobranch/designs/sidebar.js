// What the pages of this folder share when they are drawn: their title, their mark and the left-hand tree, which holds every
// design, in order, as [label, file name without .mdx]. A new design needs its line here.
export const title = 'Cobranch designs';
export const mark = './components/mark.svg';
export default [
  { label: 'Overview', designs: [
    ['Product', 'product'],
    ['Architecture', 'architecture'],
    ['Repository', 'repository'],
    ['Move to cobranch.app', 'move-to-cobranch-app'],
    ['Helm chart', 'helm-chart'],
    ['Design system', 'design-system'],
  ] },
  { label: 'People and access', designs: [
    ['Principals and permissions', 'principals-and-permissions'],
    ['Sign-in and organizations', 'sign-in-and-organizations'],
    ['Usernames', 'usernames'],
    ['Mentions', 'mentions'],
    ['Tenant isolation', 'tenant-isolation'],
    ['Public access', 'public-access'],
    ['Publication check', 'publication-check'],
    ['Quotas', 'quotas'],
  ] },
  { label: 'Code', designs: [
    ['Git hosting', 'git-hosting'],
    ['Git object storage', 'git-object-storage'],
    ['Code browsing', 'code-browsing'],
    ['Markdown diffs', 'markdown-diffs'],
    ['Mermaid diagrams', 'mermaid-diagrams'],
    ['MDX pages', 'mdx-pages'],
    ['Push scanning', 'push-scanning'],
    ['Remote mirrors', 'remote-mirrors'],
    ['Repository icons', 'repository-icons'],
  ] },
  { label: 'Branches and reviews', designs: [
    ['Branch status', 'branch-status'],
    ['Reviews', 'reviews'],
    ['Review agents', 'review-agents'],
    ['Auto-merge', 'auto-merge'],
    ['Merge queue', 'merge-queue'],
    ['Archiving branches', 'branch-archiving'],
    ['Branch numbers', 'branch-numbers'],
  ] },
  { label: 'Jobs', designs: [
    ['Jobs', 'jobs'],
    ['Job queues', 'job-queues'],
    ['Live logs', 'live-logs'],
    ['Run artifacts', 'run-artifacts'],
    ['Run ID tokens', 'run-id-tokens'],
    ['Cloud access for jobs', 'job-cloud-access'],
  ] },
  { label: 'Delivery', designs: [
    ['Delivery', 'delivery'],
    ['Delivery reconciliation', 'delivery-reconciliation'],
    ['Helm releases', 'helm-releases'],
    ['Image delivery', 'image-delivery'],
    ['Bucket delivery', 'bucket-delivery'],
  ] },
  { label: 'Agents', designs: [
    ['Agents', 'agents'],
    ['Repository agents', 'repo-agents'],
    ['Model catalog', 'model-catalog'],
  ] },
  { label: 'Claude', designs: [
    ['MCP server', 'mcp-server'],
    ['Claude Code', 'claude-code'],
    ['Live in Claude Code', 'claude-code-live'],
    ['Events in Claude Code sessions', 'claude-code-events'],
  ] },
  { label: 'Working together', designs: [
    ['Issues', 'issues'],
    ['Issue management', 'issue-management'],
    ['An agent drives an issue', 'agent-drives'],
    ['Conversations', 'conversations'],
    ['Artifacts', 'artifacts'],
  ] },
  { label: 'Console and operations', designs: [
    ['Console', 'console'],
    ['Homepage', 'homepage'],
    ['Back-office', 'back-office'],
    ['Monitoring', 'monitoring'],
    ['Backups', 'backups'],
  ] },
];
