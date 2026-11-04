import { getDocURL } from 'src/helper/docURL'
import { MouseEvent, useContext, useEffect, useState } from 'react'
import { CaretRightOutlined, CaretDownOutlined, ExclamationCircleOutlined, EditOutlined, QuestionCircleFilled, FileTextOutlined } from '@ant-design/icons'
import { Button, Input, message, Modal, Space, Tooltip, Typography } from 'antd'
import toml from 'toml'
import path from 'path-browserify'
import { useBlocker } from "react-router-dom"

import './Config.scss'
import { DkInfoContext } from '../DkInfo'
import { getDatakitConfig, saveDatakitConfig, deleteDatakitConfig } from '../../../api/api'
import ResizeBar from 'src/components/Common/ResizeBar/ResizeBar'
import { alertError, isContainerMode } from 'src/helper/helper'
import { IDatakitStat } from "src/store/type"
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'
import EditorWorkspace from 'src/components/DCAEditor/EditorWorkspace'
import { useTranslation } from 'react-i18next'
import SNMPProfiles from './SNMPProfiles'


const { Text } = Typography

type ConfigInfo = {
  name?: string
  inputName: string
  sampleConfig: string
  realConfig?: string
  path?: string
  dir?: string
  config?: string
  children?: ConfigInfo[]
  loaded?: number // 0: failed 1: success 2: modified
  missing?: boolean
  configDir?: string
  catalog?: string
  isNew?: boolean
  expand?: boolean
  isMainConf?: boolean
}

function getConfigNameFromPath(path: string, os: string): string {
  if (!path) {
    return ""
  }
  const separator = getSeparator(os)

  return path.split(separator).pop() || ""
}

function getSeparator(os: string): string {
  return !os.includes("windows") ? "/" : "\\"
}

export default function Config() {
  const { t } = useTranslation()
  const [resourceQuery, setResourceQuery] = useState('')
  const [code, setCode] = useState<string>("")
  const [createConfigVisible, setCreateConfigVisible] = useState<boolean>(false)
  const [configSaveName, setConfigSaveName] = useState<string>("")
  const [configSavePath, setConfigSavePath] = useState<string>("")
  const [enabledConfig, setEnabledConfig] = useState<ConfigInfo[]>([])
  const [datakitConfig, setDatakitConfig] = useState<ConfigInfo | undefined>()
  const [configSelected, setConfigSelected] = useState<ConfigInfo | null>(null)
  const [newConfigSelected, setNewConfigSelected] = useState<ConfigInfo | null>(null)
  const [configurableList, setConfigurableList] = useState<ConfigInfo[]>([])
  const [isEdit, setIsEdit] = useState<boolean>(false)
  const [isSample, setIsSample] = useState<boolean>(false)
  const [colWidth, setColWidth] = useState<number>(232)
  const [sourceTab, setSourceTab] = useState<'configured' | 'templates'>('configured')
  const [savedPath, setSavedPath] = useState('')
  const [showSNMPProfiles, setShowSNMPProfiles] = useState(false)
  const [profileDirty, setProfileDirty] = useState(false)

  const isAdmin = useCanManageDatakit()
  const dkInfoContext = useContext(DkInfoContext)
  const { datakit, datakitStat, setHasUnsavedChanges } = dkInfoContext
  const selectedFileMissing = Boolean(configSelected && !configSelected.isNew && (configSelected.isMainConf ? datakitConfig?.missing
    : enabledConfig.find(item => item.inputName === configSelected.inputName)?.children?.find(item => item.path === configSelected.path)?.missing))

  useEffect(() => {
    setHasUnsavedChanges?.(isEdit || profileDirty)
    return () => setHasUnsavedChanges?.(false)
  }, [isEdit, profileDirty, setHasUnsavedChanges])


  let blocker = useBlocker(
    ({ currentLocation, nextLocation }) => {
      return currentLocation.pathname !== nextLocation.pathname && (isEdit || profileDirty)
    }
  )

  useEffect(() => {
    if (blocker.state === "blocked") {
      Modal.confirm({
        title: t('confirm'),
        icon: <ExclamationCircleOutlined />,
        content: t("edit_state_away"),
        okText: t("confirm"),
        cancelText: t("cancel"),
        centered: true,
        onOk: () => {
          blocker.proceed()
        },
        onCancel() {
          blocker.reset()
        }
      })
    }
  }, [blocker, t])

  useEffect(() => {
    datakitStat && initDatakitInfo(datakitStat)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakitStat])

  // set selected config null when change datakit
  useEffect(() => {
    setConfigSelected(null)
    setIsEdit(false)
    setProfileDirty(false)
  }, [datakit])

  const checkToml = (value: string) => {
    try {
      toml.parse(value)
      return [true, null]
    } catch (error: any) {
      return [false, error]
    }
  }

  const toggleIsSample = () => {
    setIsSample(!isSample)
  }
  const helpRedirect = () => {
    if (configSelected && configSelected.inputName) {
      let key = configSelected.inputName
      window.open(getDocURL(`integrations/${key}/`))
    }
  }

  const toggle = (config) => {
    return () => {
      config.expand = !config.expand
      enabledConfig && setEnabledConfig([...enabledConfig])
    }
  }

  const editConfig = () => {
    setIsEdit(true)
  }

  const cancelEdit = () => {
    Modal.confirm({
      title: t('confirm'),
      icon: <ExclamationCircleOutlined />,
      content: t('edit_state_cancel'),
      okText: t("confirm"),
      cancelText: t("cancel"),
      centered: true,
      onOk: () => {
        setCode(configSelected?.realConfig ?? configSelected?.sampleConfig ?? '')
        setIsEdit(false)
      }
    })
  }

  const deleteConfig = async () => {
    if (!configSelected || !datakit) {
      return
    }

    const handleDelete = async () => {
      let path = configSelected?.path || ""
      if (!path) {
        return alertError(t("file_path_not_exists"))
      }

      const [err] = await deleteDatakitConfig(datakit, { path, inputName: configSelected.inputName })
      if (!err) {
        message.success(t("delete_success"))
        setIsEdit(false)
        setConfigSelected(null)
        enabledConfig.forEach((v) => {
          v.children = v.children?.filter((c) => c.path !== path)
        })
        setEnabledConfig([...enabledConfig])
      } else {
        alertError(err)
      }
    }

    Modal.confirm({
      title: t("confirm"),
      icon: <ExclamationCircleOutlined />,
      content: t("confirm_delete_config"),
      okText: t("confirm"),
      cancelText: t("cancel"),
      onOk: handleDelete,
    })

  }

  const saveConfig = async () => {
    if (configSelected?.isNew) {
      setCreateConfigVisible(true)
      return
    }

    return doSaveConfig()
  }

  const doSaveConfig = async (isForce: boolean = false): Promise<boolean> => {
    if (selectedFileMissing) { alertError(t('config.disk_file_missing_detail')); return false }
    if (!configSelected || !datakit) {
      return false
    }

    let [isCorrectToml, checkErr] = checkToml(code)
    if (!isCorrectToml) {
      Modal.info({
        title: t("config.format_error"),
        icon: <ExclamationCircleOutlined />,
        content: checkErr ? `Line ${checkErr.line}:${checkErr.column}: ${checkErr.message}` : t("config.format_error.message"),
        okText: t("confirm"),
        centered: true,
      })
      return false
    }

    let path = configSelected?.path || ""
    let isNew = configSelected?.isNew || false

    if (!isNew) {
      isForce = false
    } else {
      path = configSavePath
    }

    if (!path) {
      alertError(t("config.file_not_exists"))
      return false
    }

    const [err, data] = await saveDatakitConfig(datakit, { path, config: code, inputName: configSelected.inputName, isNew: configSelected.isNew, isForce })
    if (!err) {
      message.success(t("save_success"))
      setIsEdit(false)
      setSavedPath(path)
      setSourceTab('configured')
      setConfigSelected({
        name: getConfigNameFromPath(path, datakitStat?.os_arch || ""),
        realConfig: code,
        isMainConf: configSelected.isMainConf,
        inputName: configSelected.inputName,
        path,
        sampleConfig: configSelected.sampleConfig,
        config: configSelected.sampleConfig,
        isNew: false,
        dir: configSelected.dir,
      })
      if (datakitConfig?.path === path) {
        datakitConfig.loaded = 2
        setDatakitConfig(datakitConfig)
      } else {
        let isFound = false
        let configIndex = -1
        let selectedConfig: ConfigInfo | null = null
        enabledConfig.forEach((v, index) => {
          if (v.inputName === configSelected.inputName) {
            configIndex = index
          }

          v.children?.forEach((c) => {
            if (c.path === path) {
              isFound = true
              selectedConfig = c
              c.loaded = 2
            }
          })
        })

        if (isNew && !isFound) {
          // add to enabled list
          selectedConfig = {
            name: getConfigNameFromPath(path, datakitStat?.os_arch || ""),
            inputName: configSelected.inputName,
            path,
            sampleConfig: configSelected.sampleConfig,
            loaded: 2,
            dir: configSelected.dir,
          }

          if (configIndex > -1) {
            if (!enabledConfig[configIndex].children) {
              enabledConfig[configIndex].children = []
            }
            enabledConfig[configIndex].children?.push(selectedConfig)
          } else {
            // not found, add new input
            enabledConfig.push({
              inputName: configSelected.inputName,
              sampleConfig: configSelected.sampleConfig,
              expand: true,
              children: [selectedConfig]
            })
          }
        }

        if (selectedConfig) {
          await checkConfig(selectedConfig, true)
        }
        setEnabledConfig([...enabledConfig])
        setCreateConfigVisible(false)
      }
    } else {
      // overwrite confirm
      if (!isForce && data === "file.path.exists") {
        Modal.confirm({
          title: t("confirm"),
          icon: <ExclamationCircleOutlined />,
          content: t("config.confirm_file_cover"),
          okText: t("confirm"),
          cancelText: t("cancel"),
          centered: true,
          onOk: async () => {
            isForce = true
            return doSaveConfig(true)
          }
        })
        return false
      }
      alertError(err)
      return false
    }

    return true
  }

  const onConfigSaveNameChange = (e) => {
    let name = e.target.value
    setConfigSaveName(name)
  }

  useEffect(() => {
    const separator = getSeparator(datakitStat?.os_arch || "")
    if (configSelected && configSelected.dir && configSaveName) {
      setConfigSavePath(`${configSelected.dir}${separator}${configSaveName}`)
    } else {
      setConfigSavePath("")
    }
  }, [configSaveName, configSelected, datakitStat])

  const checkConfig = async (config: ConfigInfo, afterSave = false) => {
    if (!config.path) {
      alertError(t("config.confirm_file_not_exists"))
      return
    }
    if (!datakit) {
      return
    }
    const [err, content] = await getDatakitConfig(datakit, config.path)
    if (err) {
      console.error(err)
      alertError(t("config.get_fail"))
      return
    }
    setIsEdit(false)
    if (!afterSave) setSavedPath('')
    config.realConfig = content as string
    setConfigSelected(config)
    setNewConfigSelected(null)
    setCode(config.realConfig)
  }

  const selectConfig = (config: ConfigInfo) => {
    return async (event: MouseEvent<HTMLElement>) => {
      event.stopPropagation()
      if (isEdit) {
        Modal.confirm({
          title: t("confirm"),
          icon: <ExclamationCircleOutlined />,
          content: t('edit_state_away'),
          okText: t("confirm"),
          cancelText: t("cancel"),
          centered: true,
          onOk: () => {
            checkConfig(config)
          }
        })
      } else {
        checkConfig(config)
      }
    }
  }

  const addNewConfig = async (config: ConfigInfo) => {
    if (isEdit) {
      const isOk = await new Promise((resolve) => {
        Modal.confirm({
          title: t("confirm"),
          icon: <ExclamationCircleOutlined />,
          content: t('edit_state_away'),
          okText: t("confirm"),
          cancelText: t("cancel"),
          centered: true,
          onOk: () => {
            resolve(true)
          },
          onCancel: () => {
            resolve(false)
          }
        })
      })
      if (!isOk) {
        return
      }
    }

    setIsEdit(false)
    setNewConfigSelected(config)
    setConfigSelected(null)
    setCode(config.sampleConfig)
    const separator = getSeparator(datakitStat?.os_arch || "")
    let dir = config.configDir
    setConfigSelected({
      inputName: config.inputName,
      path: `${config.configDir}${separator}${config.catalog ? config.catalog + separator : ''}${config.inputName}.conf`,
      sampleConfig: config.sampleConfig,
      config: config.sampleConfig,
      dir,
      isNew: true
    })

    setConfigSaveName(config.inputName + ".conf")
  }

  const onSaveConfig = async () => {
    doSaveConfig().then((isSuccess) => {
      isSuccess && setCreateConfigVisible(false)
    }).catch((err) => {
      alertError(err)
      return false
    })
  }

  const initDatakitInfo = async (stat: IDatakitStat) => {
    const enabledConfig: ConfigInfo[] = []
    const configurableList: ConfigInfo[] = []
    const inputsConfig = stat?.config_info?.inputs
    if (!inputsConfig) {
      console.warn("datakit config info is empty")
      return
    }
    Object.keys(inputsConfig).forEach((inputName) => {
      if (inputName === 'self') {
        return
      }
      const info = inputsConfig[inputName]
      const configInfo: ConfigInfo = {
        inputName,
        expand: configSelected?.inputName === inputName,
        sampleConfig: info.sample_config,
        configDir: info.config_dir,
        catalog: info.catalog,
        children: info.config_paths.map((c) => {
          return {
            name: getConfigNameFromPath(c.path, stat.os_arch),
            inputName,
            path: c.path,
            sampleConfig: info.sample_config,
            loaded: c.loaded,
            missing: c.missing,
            dir: path.dirname(c.path),
            selected: configSelected?.name === inputName && c.path === configSelected.path
          }
        })
      }
      if (
        configInfo &&
        configInfo.children && configInfo.children.length > 0
      ) {
        enabledConfig.push(configInfo)
        configurableList.push(configInfo)
      } else {
        !["demo", "self"].includes(configInfo.inputName) && configurableList.push(configInfo)
      }
    })

    setEnabledConfig([...enabledConfig])
    setConfigurableList([...configurableList])
    let datakitConfig = stat?.config_info?.datakit
    if (datakitConfig && datakitConfig.config_paths?.length > 0) {
      setDatakitConfig({
        name: "datakit.conf",
        inputName: "",
        path: datakitConfig.config_paths[0].path,
        loaded: datakitConfig.config_paths[0].loaded,
        missing: datakitConfig.config_paths[0].missing,
        sampleConfig: datakitConfig.sample_config,
        isMainConf: true
      })
    }
  }

  const renderFile = (item: ConfigInfo) => {
    const selected = configSelected?.path === item.path && configSelected?.inputName === item.inputName
    return <button type="button" className={`config-file-button${selected ? ' selected' : ''}`} aria-pressed={selected}
      onClick={selectConfig(item)} disabled={item.missing} title={item.missing ? `${item.path}\n${t('config.disk_file_missing_detail')}` : item.path}>
      <FileTextOutlined aria-hidden /> <span className="config-file-name">{item.name}</span>
      {item.missing ? <span className="config-file-missing">{t('config.disk_file_missing')}</span>
        : <span aria-hidden className={`config-file-status status-${item.loaded}`} title={t(`editor_workspace.load_status_${item.loaded}`)} />}
    </button>
  }

  const openProfiles = () => {
    const open = () => {
      setCode(configSelected?.realConfig || '')
      setIsEdit(false)
      setShowSNMPProfiles(true)
    }
    if (isEdit) {
      Modal.confirm({ title: t('confirm'), content: t('edit_state_away'),
        okText: t('confirm'), cancelText: t('cancel'), onOk: open })
    } else { open() }
  }

  const matchesResource = (item: ConfigInfo) => [item.inputName, item.name, item.path, item.configDir].filter(Boolean).join(' ').toLowerCase().includes(resourceQuery.toLowerCase())
  const filteredConfig = enabledConfig.map(item => ({ ...item, children: item.children?.filter(child => matchesResource(child) || matchesResource(item)) })).filter(item => matchesResource(item) || !!item.children?.length)
  const filteredSamples = configurableList.filter(matchesResource)

  if (showSNMPProfiles) {
    return <SNMPProfiles key={datakit?.id} onBack={() => setShowSNMPProfiles(false)} onDirtyChange={setProfileDirty} />
  }

  return (
    <div className="collect-config">
      <div className="config-menu" style={{ width: colWidth, flexBasis: colWidth }}>
        <div className="config-directory-header"><strong>{t('editor_workspace.config_files')}</strong><span>{enabledConfig.length} {t('editor_workspace.collectors')}</span></div>
        <Input allowClear aria-label={t('host_explorer.resource_search')} placeholder={t('host_explorer.resource_search')} value={resourceQuery} onChange={event => setResourceQuery(event.target.value)} />
        <div className="config-source-tabs" role="tablist" aria-label={t('editor_workspace.sources')}>
          <button type="button" role="tab" id="configured-files-tab" aria-controls="configured-files-panel" aria-selected={sourceTab === 'configured'} onClick={() => setSourceTab('configured')}>{t('config.configured')} <small>{enabledConfig.reduce((total, item) => total + (item.children?.length || 0), datakitConfig ? 1 : 0)}</small></button>
          <button type="button" role="tab" id="template-files-tab" aria-controls="template-files-panel" aria-selected={sourceTab === 'templates'} onClick={() => setSourceTab('templates')}>{t('editor_workspace.official_sample')} <small>{configurableList.length}</small></button>
        </div>
        <div className="config-directory-scroll">
          <div className="enable-container" role="tabpanel" id="configured-files-panel" aria-labelledby="configured-files-tab" hidden={sourceTab !== 'configured'}>
            {datakitConfig && matchesResource(datakitConfig) && renderFile(datakitConfig)}
            {filteredConfig.map(item => <div className="config-collector-group" key={item.inputName}>
              <button type="button" className="config-group-toggle" aria-expanded={!!item.expand || !!resourceQuery}
                onClick={toggle(enabledConfig.find(original => original.inputName === item.inputName) || item)}>
                {item.expand || resourceQuery ? <CaretDownOutlined /> : <CaretRightOutlined />}
                <span>{item.inputName}</span><small>{item.children?.length || 0}</small>
              </button>
              <div hidden={!item.expand && !resourceQuery}>{item.children?.map(child => <div key={child.path}>{renderFile(child)}</div>)}</div>
            </div>)}
            {resourceQuery && !filteredConfig.length && !(datakitConfig && matchesResource(datakitConfig)) && <p className="config-no-results">{t('editor_workspace.no_matches')}</p>}
          </div>
          <div className="config-list-container" role="tabpanel" id="template-files-panel" aria-labelledby="template-files-tab" hidden={sourceTab !== 'templates'}>
            <div className="config-template-hint">{t('editor_workspace.template_hint')}
              <Tooltip title={t('config.sample_desc')}><QuestionCircleFilled /></Tooltip></div>
            <ul className="config-template-list">{filteredSamples.map(item => <li key={item.inputName}>
              <button type="button" className={newConfigSelected?.inputName === item.inputName ? 'active' : ''} onClick={() => addNewConfig(item)}>
                <FileTextOutlined aria-hidden /><span>{item.inputName}</span></button>
            </li>)}</ul>
            {!filteredSamples.length && <p className="config-no-results">{t('editor_workspace.no_matches')}</p>}
          </div>
        </div>
        <div className="config-directory-footer"><Button block onClick={openProfiles}><FileTextOutlined aria-hidden />SNMP Profiles<span className="config-profile-arrow" aria-hidden>→</span></Button></div>
          <Modal
            title={t("save_as")}
            open={createConfigVisible}
            onOk={onSaveConfig}
            onCancel={() => setCreateConfigVisible(false)}
            destroyOnHidden={true}
            okText={t("confirm")}
            cancelText={t("cancel")}
          >
            <div style={{ padding: '10px 0' }}>
              <div style={{ marginBottom: '10px' }} >{t("config.new_config_name")}：</div>
              <div>
                <Input
                  value={configSaveName}
                  onChange={onConfigSaveNameChange}
                />
              </div>
              <div style={{ marginTop: '10px', color: '#888' }}>
                <Text  >{t("config.file_path")}: {configSavePath}</Text>
              </div>
            </div>
          </Modal >
      </div>
      <ResizeBar
        oriWidth={colWidth}
        setWidth={setColWidth}
        className="config-resize"
        label={t('editor_workspace.resize_directory')}
        minWidth={200}
        maxWidth={360}
      ></ResizeBar>
      <div className="config-detail">
        {configSelected ?
          <>
            <EditorWorkspace key={configSelected.path} name={configSelected.name || (configSelected.isNew ? configSelected.inputName + '.conf.sample' : configSelected.path?.split(/[/\\]/).pop() || 'datakit.conf')}
              path={configSelected.path} category={configSelected.inputName || 'DataKit'} value={code} setValue={setCode}
              readOnly={!isEdit || selectedFileMissing} dirty={isEdit && (!!configSelected.isNew || code !== (configSelected.realConfig ?? configSelected.sampleConfig))}
              onSave={saveConfig} comparison={isSample ? configSelected.sampleConfig : undefined}
              notice={selectedFileMissing ? t('config.disk_file_missing_detail') : configSelected.isNew ? t('config.new_config_message') : savedPath === configSelected.path ? t('editor_workspace.saved_restart') : undefined}
              contextLabel={`${datakit?.host_name} / ${t('label.collector_config')} / ${configSelected.inputName || 'DataKit'}`}
              toolbarActions={<>
                {configSelected.inputName === 'snmp' && <button type="button" onClick={openProfiles}>SNMP Profiles</button>}
                <button type="button" aria-pressed={isSample} onClick={toggleIsSample}>{t('editor_workspace.compare_sample')}</button>
              </>}
              moreActions={[
                { key: 'help', label: t('help'), onClick: helpRedirect, disabled: !configSelected.inputName },
                ...(isAdmin && !isContainerMode(datakit) && !configSelected.isMainConf && !configSelected.isNew ? [{ key: 'delete', label: t('delete'), onClick: deleteConfig, disabled: isEdit || selectedFileMissing, danger: true }] : []),
              ]}
              actions={(save, saving) => <Space>
                {isAdmin && !isContainerMode(datakit) && (isEdit ? <>
                  <Button disabled={saving} onClick={cancelEdit}>{t('cancel')}</Button>
                  <Button type="primary" loading={saving} disabled={selectedFileMissing} onClick={save}>{configSelected.isNew ? t('save_as') : t('save')}</Button>
                </> : <Button type="primary" disabled={selectedFileMissing} onClick={editConfig}><EditOutlined />{configSelected.isNew ? t('editor_workspace.create_config') : t('edit')}</Button>)}
              </Space>} />
          </>
          :
          <div className="dca-editor-empty"><FileTextOutlined /><strong>{t('editor_workspace.choose_config')}</strong><span>{t('editor_workspace.choose_config_hint')}</span></div>
        }
      </div>
    </div>
  )
}
