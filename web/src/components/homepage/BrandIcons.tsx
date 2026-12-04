interface BrandIconsProps {
  size?: number;
}

export function TokshareEmblem({ size = 16 }: BrandIconsProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 20 20"
      fill="none"
      aria-hidden="true"
    >
      <rect x="2" y="3" width="7" height="4.2" rx="1.4" fill="currentColor" />
      <rect x="10.5" y="3" width="7.5" height="4.2" rx="1.4" fill="currentColor" fillOpacity="0.45" />
      <rect x="2" y="8.4" width="11" height="4.2" rx="1.4" fill="currentColor" />
      <rect x="14.5" y="8.4" width="3.5" height="4.2" rx="1.4" fill="currentColor" fillOpacity="0.45" />
      <rect x="2" y="13.8" width="5" height="4.2" rx="1.4" fill="currentColor" />
      <rect x="8.5" y="13.8" width="9.5" height="4.2" rx="1.4" fill="currentColor" fillOpacity="0.65" />
    </svg>
  );
}

export function GitHubMark({ size = 17 }: BrandIconsProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="currentColor"
      aria-hidden="true"
    >
      <path d="M12 2C6.477 2 2 6.59 2 12.253c0 4.528 2.865 8.37 6.839 9.725.5.095.682-.222.682-.493 0-.243-.009-.888-.014-1.743-2.782.619-3.369-1.374-3.369-1.374-.455-1.183-1.11-1.498-1.11-1.498-.908-.636.069-.623.069-.623 1.004.072 1.532 1.057 1.532 1.057.892 1.566 2.341 1.114 2.91.852.091-.663.349-1.114.635-1.37-2.221-.259-4.555-1.138-4.555-5.065 0-1.119.389-2.033 1.029-2.75-.103-.26-.446-1.302.098-2.714 0 0 .84-.276 2.75 1.05A9.35 9.35 0 0 1 12 6.844c.85.004 1.705.118 2.504.346 1.909-1.326 2.748-1.05 2.748-1.05.545 1.412.202 2.454.1 2.714.64.717 1.028 1.631 1.028 2.75 0 3.937-2.338 4.803-4.566 5.057.359.317.679.942.679 1.899 0 1.371-.012 2.477-.012 2.814 0 .274.18.593.688.492C19.138 20.62 22 16.779 22 12.253 22 6.59 17.523 2 12 2Z" />
    </svg>
  );
}
