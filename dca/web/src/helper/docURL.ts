import config from 'src/config'

// Resolve the documentation root in DCA so one image can serve private sites.
export function getDocURL(path: string): string {
  const brand = config.brandName === 'truewatch' ? 'truewatch' : 'guance'
  return `/docs/${brand}/${path.replace(/^\/+/, '')}`
}
