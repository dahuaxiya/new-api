/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { FileVideo } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { isStudioMedia } from '@/features/studio/studio-image'
import { StudioResultVideo } from '@/features/studio/studio-result-video'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../data/schema'

/** 仅日志所属账号可打开私有视频；管理员查看他人账单时不展示媒体入口。
 * @param props 消费日志中的本地请求号和用户，不使用上游任务号或制品地址。
 * @return 现有工作台视频的播放及下载弹窗，其他日志不渲染入口。
 */
export function StudioLogArtifact(props: { log: UsageLog }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const owner = useAuthStore((s) => s.auth.user?.id)
  const log = props.log
  if (
    !owner ||
    owner !== log.user_id ||
    log.type !== 2 ||
    !log.request_id?.startsWith('studio-video/')
  ) {
    return null
  }
  const id = log.request_id.slice('studio-video/'.length)
  const video = `/api/retail/studio/media/${id}/video`
  // 旧日志已有本地 UUID，沿用工作台的路径白名单和服务端归属检查，无须回填。
  if (!isStudioMedia(video)) return null
  return (
    <>
      <Button
        type='button'
        variant='outline'
        size='xs'
        aria-haspopup='dialog'
        onClick={() => setOpen(true)}
      >
        <FileVideo aria-hidden='true' />
        {t('Artifacts')}
      </Button>
      <Dialog
        title={t('Artifacts')}
        open={open}
        onOpenChange={setOpen}
        contentHeight='auto'
      >
        {open && <StudioResultVideo id={id} video={video} label={t('Video')} />}
      </Dialog>
    </>
  )
}
