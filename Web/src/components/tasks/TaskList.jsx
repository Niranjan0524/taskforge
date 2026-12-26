import { useEffect, useMemo, useState } from 'react'
import toast from 'react-hot-toast'
import {
  AlertCircle,
  Eye,
  Loader2,
  RefreshCcw,
  RotateCcw,
  Trash2,
  SquareX,
} from 'lucide-react'
import {
  cancelTask,
  deleteTask,
  getTask,
  getTasks,
  getTaskStatus,
} from '@/api/tasks'
import TaskFlow from './TaskFlow'

const API_BASE_URL = import.meta.env.VITE_BACKEND_URL || ''
const WS_URL =
  import.meta.env.VITE_WS_URL ||
  (API_BASE_URL
    ? `${API_BASE_URL.replace(/^http/, 'ws').replace(/\/$/, '')}/ws`
    : `${window.location.origin.replace(/^http/, 'ws')}/ws`)

const statusLabels = {
  pending: 'Pending',
  running: 'Running',
  completed: 'Completed',
  failed: 'Failed',
  cancelled:'Cancelled',
  dead:"Dead",
}

function formatDate(value) {
  if (!value) {
    return 'not set'
  }

  const date = new Date(value)

  if (Number.isNaN(date.getTime())) {
    return 'invalid date'
  }

  return new Intl.DateTimeFormat('en', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(date)
}

function shortId(id) {
  return id ? id.slice(0, 8) : 'unknown'
}

function TaskList() {
  const [tasks, setTasks] = useState([])
  const [selectedTask, setSelectedTask] = useState(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [activeTaskId, setActiveTaskId] = useState('')

  const taskCount = tasks.length

  const sortedTasks = useMemo(
    () =>
      [...tasks].sort((firstTask, secondTask) => {
        const firstDate = new Date(firstTask.created_at || 0).getTime()
        const secondDate = new Date(secondTask.created_at || 0).getTime()

        return secondDate - firstDate
      }),
    [tasks],
  )

  const loadTasks = async () => {
    setLoading(true)
    setError('')

    try {
      const taskList = await getTasks()

      setTasks(taskList)
    } catch (fetchError) {
      setError(fetchError.message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    let active = true
    let ws
    let reconnectTimer
    let refreshTimer
    let reconnectDelay = 500
    let inFlight = false
    let refreshAgain = false

    // Redis Pub/Sub can lose messages while disconnected. WebSocket events
    // invalidate the snapshot; reconnect and polling also reconcile state.
    async function refreshSnapshot() {
      if (!active) return
      if (inFlight) {
        refreshAgain = true
        return
      }
      inFlight = true
      try {
        const taskList = await getTasks()
        if (!active) return
        setTasks(taskList)
        setError('')
        setSelectedTask((current) => current
          ? taskList.find((task) => task.id === current.id) || null
          : null)
      } catch (fetchError) {
        if (active) setError(fetchError.message)
      } finally {
        inFlight = false
        if (active) {
          setLoading(false)
          if (refreshAgain) {
            refreshAgain = false
            refreshSnapshot()
          }
        }
      }
    }

    function queueRefresh() {
      clearTimeout(refreshTimer)
      refreshTimer = setTimeout(refreshSnapshot, 100)
    }

    function connect() {
      if (!active) return
      ws = new WebSocket(WS_URL)
      ws.onopen = () => {
        reconnectDelay = 500
        refreshSnapshot()
      }
      ws.onmessage = (event) => {
        let message
        try { message = JSON.parse(event.data) } catch { return }
        if (message.type === 'taskUpdate' || message.type === 'taskDeleted') {
          queueRefresh()
        }
      }
      ws.onclose = () => {
        if (!active) return
        reconnectTimer = setTimeout(connect, reconnectDelay)
        reconnectDelay = Math.min(reconnectDelay * 2, 10000)
      }
      ws.onerror = () => ws.close()
    }

    refreshSnapshot()
    connect()
    const poll = setInterval(refreshSnapshot, 10000)
    return () => {
      active = false
      clearInterval(poll)
      clearTimeout(refreshTimer)
      clearTimeout(reconnectTimer)
      if (ws) ws.close()
    }
  }, [])

  const updateTaskInList = (taskId, updates) => {
    setTasks((currentTasks) =>
      currentTasks.map((task) =>
        task.id === taskId
          ? {
              ...task,
              ...updates,
            }
          : task,
      ),
    )
  }

  const handleViewTask = async (taskId) => {
    setActiveTaskId(taskId)

    try {
      const task = await getTask(taskId)

      setSelectedTask(task)
      updateTaskInList(taskId, task)
    } catch (viewError) {
      toast.error(viewError.message)
    } finally {
      setActiveTaskId('')
    }
  }

  const handleRefreshStatus = async (taskId) => {
    setActiveTaskId(taskId)

    try {
      const result = await getTaskStatus(taskId)
      updateTaskInList(taskId, { status: result.status })
      setSelectedTask((currentTask) =>
        currentTask?.id === taskId
          ? {
              ...currentTask,
              status: result.status,
            }
          : currentTask,
      )
      toast.success(`Task ${shortId(taskId)} is ${result.status}.`)
    } catch (statusError) {
      toast.error(statusError.message)
    } finally {
      setActiveTaskId('')
    }
  }

  const handleDeleteTask = async (taskId) => {
    const shouldDelete = window.confirm(`Delete task ${shortId(taskId)}?`)

    if (!shouldDelete) {
      return
    }

    setActiveTaskId(taskId)

    try {
      await toast.promise(deleteTask(taskId), {
        loading: 'Deleting task...',
        success: `Task ${shortId(taskId)} deleted.`,
        error: (deleteError) => deleteError.message || 'Could not delete task.',
      })

      setTasks((currentTasks) => currentTasks.filter((task) => task.id !== taskId))
      setSelectedTask((currentTask) => (currentTask?.id === taskId ? null : currentTask))
    } catch {
      return
    } finally {
      setActiveTaskId('')
    }
  }

  const handleCancelTask=async(taskId)=>{
    try{
      await cancelTask(taskId);
      const task = await getTask(taskId);
      updateTaskInList(taskId, task);

    } catch {
      toast.error("Error in cancelling task");
      return
    }
  }

  if (loading) {
    return (
      <div className="state-panel">
        <Loader2 className="spin-icon" size={22} />
        <strong>Loading tasks</strong>
        <span>Fetching the latest queue state.</span>
      </div>
    )
  }

  if (error) {
    return (
      <div className="state-panel error-state">
        <AlertCircle size={22} />
        <strong>Could not load tasks</strong>
        <span>{error}</span>
        <button className="button button-secondary compact-button" type="button" onClick={loadTasks}>
          Try Again
          <RefreshCcw size={16} />
        </button>
      </div>
    )
  }

  if (!taskCount) {
    return (
      <div className="state-panel">
        <ListEmptyIcon />
        <strong>No tasks yet</strong>
        <span>Create a task to see it appear in this dashboard.</span>
        <a className="button button-primary compact-button" href="#create-task">
          Create Task
        </a>
      </div>
    )
  }

  
  
  return (<>

      <TaskFlow tasks={tasks}/>
    <div className="task-list-layout">
      

      <div className="table-toolbar">
        <span>{taskCount} tasks</span>
        <button className="icon-text-button" type="button" onClick={loadTasks}>
          <RefreshCcw size={16} />
          Refresh List
        </button>
      </div>

      <div className="task-table-wrap">
        <table className="task-table">
          <thead>
            <tr>
              <th>Task</th>
              <th>Status</th>
              <th>Priority</th>
              <th>Retries</th>
              <th>Created</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {sortedTasks.map((task) => {
              const isActive = activeTaskId === task.id

              return (
                <tr key={task.id}>
                  <td>
                    <strong>{task.type || 'unknown'}</strong>
                    <span>{shortId(task.id)}</span>
                  </td>
                  <td>
                    <span className={`status-badge ${task.status || 'pending'}`}>
                      {statusLabels[task.status] || task.status || 'Pending'}
                    </span>
                    
                  </td>
                  <td>{task.priority ?? 0}</td>
                  <td>
                    {task.retry_count ?? 0} / {task.max_retries ?? 0}
                  </td>
                  <td>{formatDate(task.created_at)}</td>
                  <td>
                    <div className="table-actions">
                      <button
                        aria-label="View task"
                        className="icon-button"
                        disabled={isActive}
                        type="button"
                        onClick={() => handleViewTask(task.id)}
                      >
                        <Eye size={16} />
                      </button>
                      <button
                        aria-label="Refresh task status"
                        className="icon-button"
                        disabled={isActive}
                        type="button"
                        onClick={() => handleRefreshStatus(task.id)}
                      >
                        {isActive ? <Loader2 className="spin-icon" size={16} /> : <RotateCcw size={16} />}
                      </button>
                      <button
                        aria-label="Delete task"
                        title={task.status === 'running' ? 'Cancel the running task before deleting' : 'Delete task'}
                        className="icon-button danger"
                        disabled={isActive || task.status === 'running'}
                        type="button"
                        onClick={() => handleDeleteTask(task.id)}
                      >
                        <Trash2 size={16} />
                      </button>
                      {task.status=="pending" || task.status=="running" ?<button
                        aria-label="Cancel task"
                        className="icon-button danger"
                        disabled={isActive}
                        type="button"
                        onClick={() => handleCancelTask(task.id)}
                      >
                        <SquareX size={16}/>
                      </button>:<></>}
                    </div>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      {selectedTask ? (
        <div className="modal-overlay" onClick={() => setSelectedTask(null)}>
          <div className="modal-content" onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <div className="code-card-header">
                <span>selected task</span>
                <strong>{shortId(selectedTask.id)}</strong>
              </div>
              <button 
                className="modal-close-btn" 
                onClick={() => setSelectedTask(null)}
                aria-label="Close modal"
              >
                ✕
              </button>
            </div>
            <div className="modal-body">
              <pre>{JSON.stringify(selectedTask, null, 2)}</pre>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  </>
  )
}

function ListEmptyIcon() {
  return (
    <span className="empty-icon" aria-hidden="true">
      <RefreshCcw size={22} />
    </span>
  )
}

export default TaskList
