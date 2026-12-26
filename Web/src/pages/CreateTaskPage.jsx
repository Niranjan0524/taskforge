import { useMemo, useState } from 'react'
import toast from 'react-hot-toast'
import {
  ArrowLeft,
  Braces,
  CheckCircle2,
  CircleAlert,
  Copy,
  Activity,
  ArrowUpRight,
  CloudSun,
  FileJson,
  Gauge,
  Plus,
  RotateCcw,
  Send,
  Info,
} from 'lucide-react'
import { createTask } from '@/api/tasks'
import TopNav from '@/components/layout/TopNav'

const payloadTemplates = {
  checksum: { text: 'Hello, TaskForge!', duration_ms: 1000 },
  send_email: {
    to: 'team@taskforge.dev',
    subject: 'Worker queue update',
    body: 'The task has been queued successfully.',
  },
  generate_report: {
    report_id: 'weekly-summary',
    format: 'pdf',
    include_charts: true,
  },
  custom: {
    source: 'manual',
    metadata: {
      requested_by: 'operator',
    },
  },
}

function formatJson(value) {
  return JSON.stringify(value, null, 2)
}

function CreateTaskPage() {
  const [taskType, setTaskType] = useState('checksum')
  const [priority, setPriority] = useState(1)
  const [maxRetries, setMaxRetries] = useState(3)
  const [payload, setPayload] = useState(formatJson(payloadTemplates.checksum))
  const [createdTask, setCreatedTask] = useState(null)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [infoIsHovered, setInfoIsHovered] = useState(false);
  const parsedPayload = useMemo(() => {
    try {
      return {
        data: JSON.parse(payload),
        error: '',
      }
    } catch (error) {
      return {
        data: null,
        error: error.message,
      }
    }
  }, [payload])

  const taskPreview = useMemo(
    () => ({
      type: taskType,
      payload: parsedPayload.data || payload,
      priority: Number(priority),
      max_retries: Number(maxRetries),
    }),
    [maxRetries, parsedPayload.data, payload, priority, taskType],
  )

  const handleTypeChange = (event) => {
    const nextType = event.target.value

    setTaskType(nextType)
    setPayload(formatJson(payloadTemplates[nextType]))
    setCreatedTask(null)
  }

  const handleSubmit = async (event) => {
    event.preventDefault()

    if (parsedPayload.error || !parsedPayload.data || Array.isArray(parsedPayload.data) || typeof parsedPayload.data !== 'object') {
      toast.error('Payload must be a valid JSON object.')
      return
    }

    setIsSubmitting(true)

    try {
      const result = await toast.promise(createTask(taskPreview), {
        loading: 'Creating task...',
        success: ({ taskDetails }) => {
          const shortId = taskDetails?.id ? taskDetails.id.slice(0, 8) : 'created'

          return `Task ${shortId} queued.`
        },
        error: (error) => error.message || 'Could not create task.',
      })

      setCreatedTask(result)
    } catch {
      setCreatedTask(null)
    } finally {
      setIsSubmitting(false)
    }
  }

  const resetForm = () => {
    setTaskType('checksum')
    setPriority(5)
    setMaxRetries(3)
    setPayload(formatJson(payloadTemplates.checksum))
    setCreatedTask(null)
  }

  return (
    <section className="app-shell">
      <TopNav />

      <div className="page-heading ">
        <a className="back-link m-5" href="#">
          <ArrowLeft size={16} />
          Home
        </a>
        <div className="create-task-note" role="note">
          <span className="free-tier-icon">
            <CloudSun size={18} />
          </span>
          <div>
            <strong>Try the full TaskForge loop</strong>
            <p>
              Create a few tasks, then open the Dashboard to watch them move in real time.
              Try cancelling a pending or running task. Cancel running tasks before deleting them.
            </p>
          </div>
        </div>
        <div className="eyebrow">
          <Plus size={16} />
          Create task
        </div>

        <h1>Shape a task before it enters the queue.</h1>
        <p>
          Configure the task type, priority, retry policy, and JSON payload.
          Submitting this form sends the request body to the backend create-task endpoint.
        </p>
      </div>

      <div className="create-grid">
        <form className="task-form" onSubmit={handleSubmit}>
          <div className="form-section-header">
            <div>
              <span>Task configuration</span>
              <h2>Queue input</h2>
            </div>
            <FileJson size={22} />
          </div>

          <label className="field-group">
            <span>Task type</span>
            <select value={taskType} onChange={handleTypeChange}>
              <option value="checksum">checksum (SHA-256)</option>
              <option value="send_email">send_email (simulation)</option>
              <option value="generate_report">generate_report (simulation)</option>
              <option value="custom">custom</option>
            </select>
          </label>

          <div className="field-row">
            <label className="field-group">
              <span className='flex items-center relative'>
                Priority 
                <div 
                  className='ml-2 cursor-pointer relative'
                  onMouseEnter={() => setInfoIsHovered(true)}
                  onMouseLeave={() => setInfoIsHovered(false)}
                >
                  <Info size={18} />
                  {infoIsHovered && (
                    <span className='absolute bottom-full left-1/2 transform -translate-x-1/2 mb-2 px-2 py-1 bg-orange-500 text-white text-[11px] rounded whitespace-nowrap pointer-events-none z-10 shadow-lg'>
                      Higher the number, higher the priority
                    </span>
                  )}
                </div>
              </span>
              <input
                min="0"
                max="10"
                type="number"
                value={priority}
                // placeholder='Priority Increases With Number..'
                onChange={(event) => setPriority(event.target.value)}
              />
            </label>

            <label className="field-group">
              <span>Max retries</span>
              <input
                min="0"
                max="10"
                type="number"
                value={maxRetries}
                onChange={(event) => setMaxRetries(event.target.value)}
              />
            </label>
          </div>

          <label className="field-group">
            <span>Payload JSON</span>
            <textarea
              spellCheck="false"
              value={payload}
              onChange={(event) => setPayload(event.target.value)}
            />
          </label>

          <div className={parsedPayload.error ? 'json-status error' : 'json-status'}>
            {parsedPayload.error ? <CircleAlert size={17} /> : <CheckCircle2 size={17} />}
            <span>{parsedPayload.error || 'Payload is valid JSON'}</span>
          </div>

          <div className="form-actions">
            <button className="button button-secondary" type="button" onClick={resetForm}>
              Reset
              <RotateCcw size={17} />
            </button>
            <button
              className="button button-primary"
              type="submit"
              disabled={Boolean(parsedPayload.error) || isSubmitting}
            >
              {isSubmitting ? 'Creating...' : 'Submit Task'}
              <Send size={17} />
            </button>
          </div>
        </form>

        <aside className="preview-panel" aria-label="Task request preview">
          <div className="console-header">
            <span>POST /api/task</span>
            <div className="status-pill">
              <span></span>
              draft
            </div>
          </div>

          <div className="preview-summary">
            <div>
              <Gauge size={18} />
              <span>Priority</span>
              <strong>{priority}</strong>
            </div>
            <div>
              <RotateCcw size={18} />
              <span>Retries</span>
              <strong>{maxRetries}</strong>
            </div>
            <div>
              <Braces size={18} />
              <span>Payload</span>
              <strong>{parsedPayload.error ? 'invalid' : 'valid'}</strong>
            </div>
          </div>

          <div className="code-card">
            <div className="code-card-header">
              <span>request body</span>
              <Copy size={16} />
            </div>
            <pre>{formatJson(taskPreview)}</pre>
          </div>

          <div className="dashboard-status-callout">
            <div className="dashboard-status-icon">
              <Activity size={18} />
            </div>
            <div>
              <span>Next stop</span>
              <p>Go to Dashboard to view the live status of the tasks.</p>
            </div>
            <a className="dashboard-status-link" href="#dashboard" aria-label="Go to Dashboard">
              <ArrowUpRight size={17} />
            </a>
          </div>

          {createdTask ? (
            <div className="created-task-card">
              <div className="code-card-header">
                <span>created task</span>
                <strong>{createdTask.status}</strong>
              </div>
              <pre>{formatJson(createdTask.taskDetails)}</pre>
            </div>
          ) : null}
        </aside>
      </div>
    </section>
  )
}

export default CreateTaskPage
