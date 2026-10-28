import { Button } from "antd";
import TextArea from "antd/lib/input/TextArea";
import { useEffect, useRef, useState } from "react";
import { testPipeline } from "src/api/api";
import { JsonView, allExpanded, defaultStyles } from 'react-json-view-lite'
import 'react-json-view-lite/dist/index.css'
import './PipelineTest.scss'
import { alertError } from "src/helper/helper";
import { CloseOutlined, PlusOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { pipelineCategoryLabel, pipelineDataCategory, pipelineDirectory } from "../pipelineLocation";

export default function PipelineTest({ datakit, fileName, category, pipeline }) {
  const { t } = useTranslation()
  const [textArr, setTextArr] = useState<string[]>([""])
  const [parsedText, setParsedText] = useState<any>(null)
  const [checkedSampleIndex, setCheckedSampleIndex] = useState<number>(0)
  const [running, setRunning] = useState(false)
  const [testError, setTestError] = useState('')
  const request = useRef({ version: 0 })

  useEffect(() => {
    const tracker = request.current
    tracker.version++
    setParsedText(null)
    setTestError('')
    setRunning(false)
    return () => { tracker.version++ }
  }, [pipeline, fileName, category, datakit.id, textArr])

  const test = async (index?: number) => {
    if (!textArr) {
      return alertError(t("error_input_content_empty"))
    }

    if (index === undefined) {
      index = checkedSampleIndex
    }

    if (!textArr[index]?.length) {
      return
    }

    const dataCategory = pipelineDataCategory(category)

    const currentRequest = ++request.current.version
    setRunning(true)
    setTestError('')
    try {
      const [err, data] = await testPipeline(datakit, {
      category: dataCategory,
      pipeline: {
        [dataCategory]: { [fileName]: pipeline }
      },
      script_name: fileName,
      data: [textArr[index]]
    })
      if (currentRequest !== request.current.version) return
      if (err) {
        setParsedText(null)
        setTestError(String(err))
        return alertError(err)
      }
      setParsedText(data || {})
    } catch (error) {
      if (currentRequest === request.current.version) { setTestError(String(error)); alertError(error) }
    } finally {
      if (currentRequest === request.current.version) setRunning(false)
    }
  }
  useEffect(() => {
    test(checkedSampleIndex)
  }, [checkedSampleIndex]) // eslint-disable-line react-hooks/exhaustive-deps

  const setText = (index, value) => {
    let arr = [...textArr]
    if (arr[index] !== undefined) {
      arr[index] = value
    }

    setTextArr(arr)
  }

  const addSample = () => {
    if (textArr.length >= 3) {
      return
    }

    textArr.push("")
    setTextArr([...textArr])
  }

  const deleteSample = (index) => {
    if (textArr.length === 1) {
      return
    }
    const remaining = textArr.filter((_, item) => item !== index)
    setTextArr(remaining)
    setCheckedSampleIndex(current => Math.max(0, Math.min(current > index ? current - 1 : current, remaining.length - 1)))
  }
  return (
    <div className="pipeline_test-container">
      <div className="pipeline-test-heading"><strong>{t('editor_workspace.test_samples')}</strong><span>{fileName}</span><span>{t("pipeline.data_category")}: {pipelineCategoryLabel(category, t)} · {t("pipeline.script_directory")}: {pipelineDirectory(category)}</span>
        <p>{t('editor_workspace.test_draft')}</p></div>
      <div className="text">
        {
          textArr.map((v, i) => {
            return <div className="text-content" key={i}>
              <TextArea
                aria-label={`${t('sample')}${i + 1}`}
                placeholder={t('editor_workspace.sample_placeholder')}
                value={v}
                autoSize={{ minRows: 3, maxRows: 3 }}
                onChange={({ target: { value } }) => setText(i, value)}
              ></TextArea>
              {
                textArr.length > 1 &&
                <button type="button" className="delete" aria-label={`${t('delete')} ${t('sample')}${i + 1}`} onClick={() => deleteSample(i)}>
                  <CloseOutlined />
                </button>
              }
            </div>

          })
        }
      </div>

      <div className="setting-content">
        <button type="button" disabled={textArr.length >= 3} className={textArr.length >= 3 ? "add-sample disabled" : "add-sample"} onClick={addSample}>
          <PlusOutlined /> {t("pipeline.add_sample")}
        </button>
        <div className="test-button">
          <Button size="small" onClick={() => test()} loading={running} disabled={running || !textArr[checkedSampleIndex]?.length}><span className="fth-iconfont-play1"></span> &nbsp;{t(running ? 'editor_workspace.test_running' : "pipeline.start_test")}</Button>
        </div>

      </div>
      <div className="result">
        <div className="header">
          <div className="title">{t("pipeline.basic_info")}</div>
          <ul className="sample-tabs">
            {
              textArr.map((v, i) => {
                return <li
                  key={i}
                  className={checkedSampleIndex === i ? "active" : ""}
                  onClick={() => setCheckedSampleIndex(i)}
                ><button type="button" aria-pressed={checkedSampleIndex === i}>{t("sample")}{i + 1}</button></li>
              })
            }
          </ul>
        </div>
        <div className="result-content">
          {testError && <div role="alert" className="pipeline-test-error">{testError}</div>}
          {parsedText === null ? <div className="pipeline-test-empty">{t('editor_workspace.test_empty')}</div> : <JsonView
            data={parsedText}
            shouldExpandNode={allExpanded}
            style={defaultStyles}
          />}
        </div>
      </div>
    </div>
  )
}
