import { useContext, useEffect, useState } from "react";
import { CopyOutlined, DownOutlined, EditOutlined, ExclamationCircleOutlined, PlusCircleOutlined, QuestionCircleOutlined, SaveOutlined, SnippetsOutlined, ToolOutlined } from "@ant-design/icons";
import { useBlocker } from "react-router-dom";
import { Button, Checkbox, Dropdown, Form, Input, MenuProps, message, Modal, Space, Tooltip, Typography } from "antd";

import { DkInfoContext } from "../DkInfo";
import { Item } from '../../Common/FileList/FileList'
import './Pipeline.scss'
import { createPipeline, deletePipeline, getPipelineDetail, getPipelineList, PipelineInfo, updatePipeline } from "src/api/api";
import PipelineTest from "./PipelineTest/PipelineTest";
import { alertError, isContainerMode } from "src/helper/helper";
import { useCanManageDatakit } from "src/hooks/useIsAdmin";
import EditorWorkspace from "src/components/DCAEditor/EditorWorkspace";
import { useTranslation } from "react-i18next";
import { pipelineCategoryLabel, pipelineDirectory, pipelineFilePath as getFilePath } from "./pipelineLocation";

const { Text } = Typography

const DEFAULT_CATEGORY = "default"

function isPipelineName(name?: string): boolean {
  if (!name) {
    return false
  }

  const fileName = name.split(/[/\\]/).pop()
  return !!(fileName && fileName.endsWith(".p"))
}

type ValidateStatus = Parameters<typeof Form.Item>[0]['validateStatus'];

type selectedItem = {
  name: string
  category: string
  content: string
  path: string
}

export default function Pipeline() {
  const { t } = useTranslation()
  const [resourceQuery, setResourceQuery] = useState('')
  const [includeContent, setIncludeContent] = useState(false)
  const [searchContents, setSearchContents] = useState<Record<string, string>>({})
  const [contentLoading, setContentLoading] = useState(false)
  const [contentError, setContentError] = useState(false)
  const [fileData, setFileData] = useState<Record<string, any>>({})
  const [fileCategory, setFileCategory] = useState<MenuProps['items']>()
  const [selected, setSelected] = useState<selectedItem | null>(null)
  const [isEdit, setIsEdit] = useState<boolean>(false)
  const [code, setCode] = useState<string>("")
  const [isModalVisible, setIsModalVisible] = useState(false);
  const [isTest, setIsTest] = useState(false);

  const isAdmin = useCanManageDatakit()

  const [isCopy, setIsCopy] = useState(false)
  const [currentCategory, setCurrentCategory] = useState("default")
  const [currentFiles, setCurrentFiles] = useState<Item[]>([])

  const { datakit, setHasUnsavedChanges } = useContext(DkInfoContext)
  useEffect(() => { setHasUnsavedChanges?.(isEdit); return () => setHasUnsavedChanges?.(false) }, [isEdit, setHasUnsavedChanges])

  let blocker = useBlocker(
    ({ currentLocation, nextLocation }) => {
      return currentLocation.pathname !== nextLocation.pathname && isEdit
    }
  )

  const defaultMenu = <span>{t("pipeline.root_directory")} <Tooltip placement="right" title={t("pipeline.default_menu_message")}><QuestionCircleOutlined /></Tooltip></span>

  useEffect(() => {
    if (blocker.state === "blocked") {
      Modal.confirm({
        title: t("confirm"),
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
    if (!includeContent || !datakit) return
    let active = true
    setContentLoading(true); setContentError(false)
    const files = (fileData[currentCategory] || []) as Item[]
    const loaded: Record<string, string> = {}
    let cursor = 0
    let failed = false
    Promise.all(Array.from({ length: Math.min(4, files.length) }, async () => {
      while (cursor < files.length && active) {
        const file = files[cursor++]
        try {
          const [error, detail] = await getPipelineDetail(datakit, file.name, currentCategory === DEFAULT_CATEGORY ? '' : currentCategory)
          if (error) failed = true
          else loaded[file.name] = typeof detail === 'string' ? detail : detail?.content || ''
        } catch { failed = true }
      }
    })).then(() => { if (active) { setSearchContents(loaded); setContentLoading(false); setContentError(failed) } })
    return () => { active = false }
  }, [includeContent, currentCategory, fileData, datakit])

  const [form] = Form.useForm()
  const [fileName, setFileName] = useState<{
    value: string;
    validateStatus?: ValidateStatus;
    errorMsg?: string | null;
  }>({
    value: '',
  })

  const validateFileName = (
    name: string,
  ): { validateStatus: ValidateStatus; errorMsg: string | null } => {
    if (isPipelineName(name)) {
      return {
        validateStatus: 'success',
        errorMsg: null,
      };
    }
    return {
      validateStatus: 'error',
      errorMsg: t("pipeline.file_name_invalid_message"),
    };
  }

  const newPipeline = async (category: string) => {
    setCurrentCategory(category)
    setIsCopy(false)
    setIsModalVisible(true)
  }

  useEffect(() => {
    initFileList()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakit])

  useEffect(() => {
    let category = currentCategory === "default" ? DEFAULT_CATEGORY : currentCategory
    setCurrentFiles(fileData[category])
  }, [currentCategory, fileData])

  useEffect(() => {
    if (!selected) return
    setCode(selected.content || "")
  }, [selected])

  if (!datakit) {
    return
  }
  const doSelectFile = async (f) => {
    let dirName = currentCategory
    if (dirName === DEFAULT_CATEGORY) {
      dirName = ""
    }

    setIsTest(false)
    const [err, detail] = await getPipelineDetail(datakit, f.name, dirName)
    if (err) {
      alertError(err)
      return
    }
    setIsEdit(false)
    if (detail) {
      if (typeof detail === "string") { // deprecated.
        setCode(detail)
        setSelected({ name: f.name, category: currentCategory, path: "", content: detail })
      } else {
        setCode(detail.content)
        setSelected({ name: f.name, path: detail.path, content: detail.content, category: currentCategory })
      }
    }

  }

  const selectFile = async (f) => {
    if (isEdit) {
      Modal.confirm({
        title: t("confirm"),
        icon: <ExclamationCircleOutlined />,
        content: t("edit_state_away"),
        okText: t("confirm"),
        cancelText: t("cancel"),
        centered: true,
        onOk: () => {
          doSelectFile(f)
        }
      })
    } else {
      doSelectFile(f)
    }
  }

  const onFileNameChange = (e) => {
    setFileName({
      ...validateFileName(e.target.value),
      value: e.target.value
    })
  }

  const copyFile = () => {
    setIsCopy(true)
    setIsModalVisible(true)
  }

  const save = async () => {
    if (!selected) return

    if (!selected.name || !code) {
      return alertError(t("file_name_content_empty"))
    }
    const pipeline: PipelineInfo = { fileName: selected.name, content: code, category: selected.category === DEFAULT_CATEGORY ? "" : selected.category }
    const [err] = await updatePipeline(datakit, pipeline)
    if (err) {
      return alertError(err)
    }

    message.success(t("edit_success"))
    setSelected({ ...selected, content: code })

    setIsEdit(false)
  }
  const edit = () => {
    setIsEdit(true)
  }
  const test = () => {
    setIsTest(!isTest)
  }

  const cancelEdit = () => {
    Modal.confirm({
      title: t("confirm"),
      icon: <ExclamationCircleOutlined />,
      content: t("edit_state_cancel"),
      okText: t("confirm"),
      cancelText: t("cancel"),
      centered: true,
      onOk: () => {
        setIsEdit(false)
        setCode(selected ? selected.content : "")
      }
    })
  }

  const deletePipelineFile = async () => {
    if (!selected) {
      return
    }

    const handleDelete = async () => {
      let [err] = await deletePipeline(datakit, { category: selected.category === DEFAULT_CATEGORY ? "" : selected.category, fileName: selected.name })

      if (err) {
        alertError(err)
      } else {
        message.success(t("delete_success"))
        setSelected(null)
        initFileList()
      }
    }

    Modal.confirm({
      title: t('confirm'),
      icon: <ExclamationCircleOutlined />,
      content: t("confirm_delete_file"),
      okText: t("confirm"),
      cancelText: t("cancel"),
      onOk: handleDelete,
    })
  }

  const handleOk = async () => {
    try {
      let { fileName } = await form.validateFields()
      if (isPipelineName(fileName)) {
        const name = (fileName as string).endsWith(".p") ? fileName : (fileName + ".p")
        const [err, data] = await createPipeline(datakit, { fileName: name, content: isCopy ? code : "", category: currentCategory === DEFAULT_CATEGORY ? "" : currentCategory })
        if (err) {
          return alertError(err)
        }
        message.success(t("save_success"))
        await initFileList()
        const newItem: selectedItem = {
          name,
          path: getFilePath(data, datakit.os),
          content: isCopy ? code : "",
          category: currentCategory === "" ? DEFAULT_CATEGORY : currentCategory
        }
        setSelected(newItem)
        setCode(newItem.content)
        setIsModalVisible(false)
        setFileName({ value: "" })
        setIsEdit(false)
        setCurrentCategory(currentCategory)
      } else {
        setFileName({
          ...validateFileName(fileName.value),
          value: fileName.value
        })
      }
    } catch (err) {
      console.error(err)
    }
  }
  const handleCancel = () => {
    setIsModalVisible(false)
    setFileName({ value: "" })
  }

  const selectCategory: MenuProps["onClick"] = ({ key }) => {
    if (key === currentCategory) return
    const change = () => { setCurrentCategory(key); setSelected(null); setCode(''); setIsEdit(false); setIsTest(false) }
    if (isEdit) Modal.confirm({ title: t('confirm'), content: t('edit_state_away'), okText: t('confirm'), cancelText: t('cancel'), onOk: change })
    else change()
  }

  const initFileList = async () => {
    const [err, pipelineFileList] = await getPipelineList(datakit)
    if (err) {
      alertError(err)
      return
    }

    let fileData: Record<string, Item[]> = { [DEFAULT_CATEGORY]: [] }

    pipelineFileList?.forEach((pipeline) => {
      const name = pipeline.fileName
      let category = pipeline.category
      if (!name && !category) {
        return
      }

      if (!category) {
        category = DEFAULT_CATEGORY
      }

      let files = fileData[category]
      if (!files) {
        fileData[category] = []
        files = fileData[category]
      }

      if (name) {
        const f: Item = {
          name,
          content: pipeline.content || "",
          path: getFilePath(pipeline, datakit.os), //pipeline.fileDir + "/" + name,
        }
        files.push(f)
      }
    })

    const fileItems: MenuProps['items'] = []
    for (let k in fileData) {
      fileItems.push(
        {
          key: k,
          label: k === DEFAULT_CATEGORY ? t("pipeline.root_directory") : pipelineDirectory(k),
        }
      )
    }

    setFileCategory(fileItems)
    setFileData(fileData)
    setCurrentFiles(fileData[currentCategory])
    setSelected(null)
  }

  return (
    <div className="pipeline-container">
      <div className="file-info tab-container">
        <div className="file-list" style={{ borderRightWidth: 1 }}>
          <div className="content"
            style={{
              width: 232,
              border: "none",
              overflowX: "hidden",
              transition: "width .5s",
            }}
          >
            <Input allowClear style={{ margin: '12px', width: 'calc(100% - 24px)' }} placeholder={t('host_explorer.pipeline_search')} value={resourceQuery} onChange={event => setResourceQuery(event.target.value)} />
            <Checkbox style={{ margin: '0 12px 12px' }} checked={includeContent} onChange={event => setIncludeContent(event.target.checked)}>{t('host_explorer.include_content')}</Checkbox>
            <div className="pipeline-directory-label">{t("pipeline.script_directory")}</div>
            <Dropdown
              menu={{ items: fileCategory, onClick: selectCategory }}
            >
              <div className="title">
                <Space>
                  <SnippetsOutlined />
                  {currentCategory === DEFAULT_CATEGORY ? defaultMenu : pipelineDirectory(currentCategory)}
                </Space>
                <DownOutlined />
              </div>
            </Dropdown>
            {isAdmin && !isContainerMode(datakit) &&
              <div className="new-button">
                <div className="wrap" onClick={() => newPipeline(currentCategory)}>
                  <Space>
                    <PlusCircleOutlined />
                    {t("pipeline.new_pipeline")}
                  </Space>

                </div>
              </div>
            }
            {contentLoading && <div style={{ padding: 12 }}>{t('host_explorer.loading_content')}</div>}
            {contentError && <div role="alert" style={{ padding: 12 }}>{t('network_error')}</div>}
            <div className="files">
              {
                currentFiles &&
                currentFiles.filter((v: any) => [currentCategory, v.name, v.path, includeContent ? searchContents[v.name] : ''].filter(Boolean).join(' ').toLowerCase().includes(resourceQuery.toLowerCase())).map((v: any) => {
                  return <div key={v.name} className={selected?.name === v.name ? "item selected" : "item"} onClick={() => selectFile(v)} >
                    <Text
                      style={{ width: 150 }}
                      ellipsis={{ tooltip: { placement: "rightBottom" } }}
                    >
                      {v.name}
                    </Text>
                  </div>
                })
              }
            </div>
          </div>
        </div>
        <div className="file-detail">
          {selected ?
            <>
              <EditorWorkspace key={`${selected.category}/${selected.name}`} name={selected.name} path={selected.path} category={`${t("pipeline.data_category")}: ${pipelineCategoryLabel(selected.category, t)}`}
                contextLabel={`${datakit.host_name} / Pipelines / ${pipelineDirectory(selected.category)}${selected.name}`}
                language="pipeline" value={code} setValue={setCode} readOnly={!isEdit} dirty={isEdit && code !== selected.content}
                onSave={save} sidePanel={isTest ? <PipelineTest datakit={datakit} fileName={selected.name} pipeline={code} category={selected.category} /> : undefined}
                moreActions={isAdmin && !isContainerMode(datakit) ? [{ key: 'delete', label: t('delete'), disabled: isEdit, danger: true, onClick: deletePipelineFile }] : undefined}
                actions={(saveFile, saving) => (
                    <Space>
                      {
                        isAdmin && !isContainerMode(datakit) &&

                        (

                          !isEdit ?
                            <>
                              <Button size="small" type="primary" className="button" onClick={edit}>
                                <EditOutlined />
                                {t("edit")}
                              </Button>
                              <Button size="small" className="button" onClick={copyFile}>
                                <CopyOutlined />
                                {t("clone")}
                              </Button>
                            </>
                            :
                            <>
                              <Button size="small" type="primary" className="button" loading={saving} onClick={saveFile}>
                                <SaveOutlined />
                                {t("save")}
                              </Button>
                              <Button size="small" className="button" disabled={saving} onClick={cancelEdit}>
                                {t("cancel")}
                              </Button>
                            </>)
                      }
                      {
                        isAdmin && !isContainerMode(datakit) &&
                        <>
                          <Button size="small" className="button" onClick={test}>
                            <ToolOutlined />
                            <span >{isTest ? t("pipeline.close_test") : t("pipeline.test")}</span>
                          </Button>

                        </>
                      }
                    </Space>
                )} />
            </>
            :
            <div></div>
          }
        </div>

      </div>

      <Modal
        title={`${isCopy ? t("clone") : t("pipeline.new")} Pipeline`}
        open={isModalVisible}
        onOk={handleOk}
        onCancel={handleCancel}
        destroyOnClose={true}
        okText={t("confirm")}
        cancelText={t("cancel")}
      >
        <div style={{ padding: "50px 50px 10px 50px" }}>
          <div style={{ paddingBottom: "5px", fontSize: "14px" }}>{t("pipeline.name")}</div>
          <Form
            autoComplete="off"
            name="basic"
            form={form}
            preserve={false}
            labelCol={{ span: 0 }}
            wrapperCol={{ span: 24 }}
          >
            <Form.Item
              label=""
              name="fileName"
              validateStatus={fileName.validateStatus}
              help={fileName.errorMsg || ""}
              initialValue={fileName.value}
            >
              <Input value={fileName.value} onChange={onFileNameChange} />
            </Form.Item>
          </Form>
        </div>
      </Modal>
    </div>
  )
}
