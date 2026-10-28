import { pipelineDataCategory, pipelineDirectory, pipelineFilePath } from './pipelineLocation'

it('keeps the root directory separate from its logging data category', () => {
  expect(pipelineDirectory('default')).toBe('pipeline/')
  expect(pipelineDataCategory('default')).toBe('logging')
  expect(pipelineDirectory('metric')).toBe('pipeline/metric/')
  expect(pipelineDataCategory('metric')).toBe('metric')
})

it('handles both list and creation paths without duplicating a category directory', () => {
  expect(pipelineFilePath({ fileDir: '/datakit/pipeline/metric', category: 'metric', fileName: 'cpu.p' })).toBe('/datakit/pipeline/metric/cpu.p')
  expect(pipelineFilePath({ fileDir: '/datakit/pipeline', category: 'metric', fileName: 'cpu.p' })).toBe('/datakit/pipeline/metric/cpu.p')
  expect(pipelineFilePath({ fileDir: 'C:\\datakit\\pipeline\\metric', category: 'metric', fileName: 'cpu.p' }, 'windows')).toBe('C:\\datakit\\pipeline\\metric\\cpu.p')
  expect(pipelineFilePath({ fileDir: '/datakit/pipeline', category: 'default', fileName: 'default.p' })).toBe('/datakit/pipeline/default.p')
})
