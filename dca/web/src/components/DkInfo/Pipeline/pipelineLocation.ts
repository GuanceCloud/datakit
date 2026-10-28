import { PipelineInfo } from 'src/api/api'

export const ROOT_PIPELINE_DIRECTORY = 'default'

// Root scripts use logging; "default" is only the legacy API directory alias.
export const pipelineDataCategory = (directory: string) => !directory || directory === ROOT_PIPELINE_DIRECTORY ? 'logging' : directory

export const pipelineDirectory = (directory: string) => `pipeline/${!directory || directory === ROOT_PIPELINE_DIRECTORY ? '' : directory + '/'}`

export function pipelineCategoryLabel(directory: string, translate: (key: string) => string): string {
  const category = pipelineDataCategory(directory)
  if (!['logging', 'metric', 'tracing', 'rum', 'network', 'object', 'custom_object', 'security', 'profiling'].includes(category)) return category
  return `${translate('pipeline.data_types.' + category)} (${category})`
}

export function pipelineFilePath(item?: PipelineInfo | null, os = 'linux'): string {
  if (!item?.fileDir || !item.fileName) return ''
  const separator = os === 'windows' ? '\\' : '/'
  const base = item.fileDir.replace(/[/\\]+$/, '')
  const category = item.category === ROOT_PIPELINE_DIRECTORY ? '' : item.category
  // List responses include the category in fileDir; creation responses use the root.
  const categoryPath = category && base.split(/[/\\]/).pop() !== category ? separator + category : ''
  return base + categoryPath + separator + item.fileName
}
