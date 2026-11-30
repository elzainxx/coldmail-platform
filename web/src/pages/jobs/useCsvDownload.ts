// "Download CSV" of a job's results: the request, the file handed to the browser, the toast and the failure. It lives here (and not in the results section) because the button is in the
// header of the page, beside the title; the failure is shown under the header. The request goes through the API client, so it carries the Authorization header.
import { useRef, useState } from 'react'
import { jobsApi } from '../../api/endpoints.ts'
import { saveBlob } from '../../api/download.ts'
import type { ApiError } from '../../api/errors.ts'
import { isAbortError } from '../../api/errors.ts'
import type { Job } from '../../api/types.ts'
import { t } from '../../copy/index.ts'
import { useToast } from '../../ui/index.ts'
import { csvFileName } from './format.ts'
import { asApiError } from './useRemote.ts'

export interface CsvDownload {
  /** ask for the file: a second press while one is on its way does nothing */
  download: () => Promise<void>
  /** the request is running */
  downloading: boolean
  /** why the last try failed, or null */
  error: ApiError | null
}

/** The download of one job's results; `job` is undefined while the page has not loaded it (then `download` does nothing). */
export function useCsvDownload(job: Job | undefined): CsvDownload {
  const toast = useToast()
  const [downloading, setDownloading] = useState(false)
  const [error, setError] = useState<ApiError | null>(null)
  const running = useRef(false)

  const download = async () => {
    if (job === undefined || running.current) return
    running.current = true
    setDownloading(true)
    setError(null)
    try {
      // Through the API client, so the request carries the Authorization header; the file is then handed to the browser as a download.
      saveBlob(await jobsApi.resultsCsv(job.id), csvFileName(job))
      toast.notify(t('jobs.csv.ready'), { tone: 'success' })
    } catch (e) {
      if (!isAbortError(e)) setError(asApiError(e))
    } finally {
      running.current = false
      setDownloading(false)
    }
  }

  return { download, downloading, error }
}
