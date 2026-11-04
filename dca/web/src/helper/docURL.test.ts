import config from 'src/config'
import { getDocURL } from './docURL'

it.each(['guance', 'truewatch'])('routes all %s help links through deployment configuration', brand => {
  const previous = config.brandName
  try {
    config.brandName = brand
    expect(getDocURL('/datakit/dca')).toBe(`/docs/${brand}/datakit/dca`)
    expect(getDocURL('integrations/snmp/')).toBe(`/docs/${brand}/integrations/snmp/`)
    expect(getDocURL('management/overall-blacklist/')).toBe(`/docs/${brand}/management/overall-blacklist/`)
  } finally { config.brandName = previous }
})
