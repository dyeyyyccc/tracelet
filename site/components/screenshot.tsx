import { getImageProps, type StaticImageData } from 'next/image';

type Props = {
  alt: string;
  light: StaticImageData;
  /** Shown instead of light when the visitor prefers a dark theme. */
  dark?: StaticImageData;
  lazy?: boolean;
};

/** A screenshot of tracelet view, swapped for its dark version in dark mode. */
export function Screenshot({ alt, light, dark, lazy }: Props) {
  const common = { alt, className: 'shot', loading: lazy ? 'lazy' : 'eager', sizes: '(max-width: 1120px) 100vw, 1040px' } as const;
  const { props: img } = getImageProps({ ...common, src: light });
  if (!dark) return <img {...img} alt={alt} />;
  // Images are unoptimized (static export), so there is a src and no srcSet.
  const { props: darkImg } = getImageProps({ ...common, src: dark });
  return (
    <picture>
      <source srcSet={darkImg.srcSet ?? darkImg.src} media="(prefers-color-scheme: dark)" />
      <img {...img} alt={alt} />
    </picture>
  );
}
