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
import { zodResolver } from '@hookform/resolvers/zod'
import { useId, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { SettingsCard } from '../components/settings-card'
import {
  isUpstreamErrorStatus,
  maxUpstreamErrorMessageLength,
  upstreamErrorRuleForm,
  type UpstreamErrorRuleForm,
} from './lib/upstream-error-rule-form'
import { UpstreamErrorPreview } from './upstream-error-preview'
import type {
  UpstreamErrorDisplayRule,
  UpstreamErrorGroup,
} from './upstream-errors-api'

function ruleFormValues(group: UpstreamErrorGroup): UpstreamErrorRuleForm {
  const rule = group.rule
  const defaultStatus =
    [
      rule.mode === 'inherit' ? 0 : rule.status_code,
      group.original_status_code,
      group.fallback.status_code,
    ].find(isUpstreamErrorStatus) ?? 503
  if (rule.mode === 'inherit') {
    return {
      mode: 'inherit',
      status: String(defaultStatus),
      message: '',
      approved: false,
    }
  }
  return {
    mode: rule.mode,
    status: String(defaultStatus),
    message: rule.mode === 'custom' ? rule.message : '',
    approved: false,
  }
}

export function UpstreamErrorRuleEditor(props: {
  group: UpstreamErrorGroup
  readOnly: boolean
  onSave: (rule: UpstreamErrorDisplayRule) => Promise<void>
  onRefresh: () => void
  saving: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const [confirm, setConfirm] = useState<UpstreamErrorDisplayRule>()
  const [saveError, setSaveError] = useState<unknown>()
  const [sample] = useState(props.group.sample_message.trim())
  const group = props.group
  const messageOnly =
    group.error_type === 'task_failure' ||
    group.error_type === 'task_stream_failure'
  const {
    control,
    register,
    handleSubmit,
    watch,
    setValue,
    formState: { errors, isDirty, isValid },
  } = useForm<UpstreamErrorRuleForm>({
    resolver: zodResolver(upstreamErrorRuleForm),
    defaultValues: ruleFormValues(group),
    mode: 'onChange',
  })
  const [mode, approved, status, message] = watch([
    'mode',
    'approved',
    'status',
    'message',
  ])
  const enabled = group.rule.mode !== 'inherit'
  const canConfigure = group.configurable && !props.readOnly
  const canRestore = enabled && !props.readOnly
  const sampleAvailable =
    sample.length > 0 && [...sample].length <= maxUpstreamErrorMessageLength

  let previewMessage = group.fallback.message
  let previewStatus = group.fallback.status_code
  if (mode !== 'inherit') {
    previewStatus = Number(status)
    previewMessage = mode === 'sample' ? sample : message.trim()
    if (!isDirty && group.rule.mode !== 'inherit') {
      previewMessage = group.rule.message
    }
  }

  function requestSave(values: UpstreamErrorRuleForm) {
    if (
      values.mode !== 'inherit' &&
      canConfigure &&
      (values.mode === 'custom' || sampleAvailable)
    ) {
      setConfirm({
        mode: values.mode,
        status_code: Number(values.status),
        message: values.mode === 'sample' ? sample : values.message.trim(),
      })
    }
  }

  async function saveConfirmedRule() {
    if (!confirm) return
    setSaveError(undefined)
    try {
      await props.onSave(confirm)
    } catch (error) {
      setSaveError(error)
    }
    setConfirm(undefined)
  }

  return (
    <SettingsCard
      title={group.error_code || group.error_type || t('Error')}
      description={t('This rule applies to all channels and models.')}
      className='min-w-0 self-start'
    >
      <div className='space-y-4'>
        <Collapsible className='bg-muted/40 rounded-md border'>
          <CollapsibleTrigger
            render={<Button variant='ghost' className='w-full justify-start' />}
          >
            {t('Diagnostic sample and fallback')}
          </CollapsibleTrigger>
          <CollapsibleContent className='space-y-2 p-3 pt-0'>
            <p className='text-muted-foreground text-xs'>
              {t('Sanitized error sample')}
            </p>
            <p className='max-h-48 overflow-auto text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
              {sample || '—'}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t('Original rules for this sample')}
              {!messageOnly && ` · HTTP ${group.fallback.status_code}`}
            </p>
            <p className='text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
              {group.fallback.message}
            </p>
          </CollapsibleContent>
        </Collapsible>
        {!group.configurable && (
          <Alert>
            <AlertDescription>
              {t('This error cannot be enabled as a global rule.')}
            </AlertDescription>
          </Alert>
        )}
        {canConfigure && (
          <form className='space-y-4' onSubmit={handleSubmit(requestSave)}>
            <div
              className={messageOnly ? undefined : 'grid gap-3 sm:grid-cols-2'}
            >
              <Field>
                <FieldLabel htmlFor={`${id}-mode`}>
                  {t('Display mode')}
                </FieldLabel>
                <NativeSelect
                  id={`${id}-mode`}
                  disabled={props.saving}
                  {...register('mode', {
                    onChange: () => setValue('approved', false),
                  })}
                >
                  <NativeSelectOption value='inherit'>
                    {t('Use original rules')}
                  </NativeSelectOption>
                  <NativeSelectOption
                    value='sample'
                    disabled={!sampleAvailable}
                  >
                    {t('Approve a fixed sample')}
                  </NativeSelectOption>
                  <NativeSelectOption value='custom'>
                    {t('Custom message')}
                  </NativeSelectOption>
                </NativeSelect>
              </Field>
              {!messageOnly && (
                <Field data-invalid={Boolean(errors.status)}>
                  <FieldLabel htmlFor={`${id}-status`}>
                    {t('Public HTTP status')}
                  </FieldLabel>
                  <Input
                    id={`${id}-status`}
                    type='number'
                    min={400}
                    max={599}
                    step={1}
                    disabled={mode === 'inherit' || props.saving}
                    aria-invalid={Boolean(errors.status)}
                    aria-describedby={
                      errors.status ? `${id}-status-error` : undefined
                    }
                    {...register('status')}
                  />
                  {errors.status && (
                    <FieldError id={`${id}-status-error`}>
                      {t('Enter a whole HTTP status code from 400 to 599.')}
                    </FieldError>
                  )}
                </Field>
              )}
            </div>
            {mode === 'sample' && (
              <Field orientation='horizontal'>
                <Controller
                  control={control}
                  name='approved'
                  render={({ field }) => (
                    <Checkbox
                      id={`${id}-approval`}
                      checked={field.value}
                      onCheckedChange={field.onChange}
                      disabled={props.saving}
                      aria-describedby={`${id}-approval-note`}
                    />
                  )}
                />
                <div className='space-y-1'>
                  <FieldLabel htmlFor={`${id}-approval`}>
                    {t('I approve this exact text for all users.')}
                  </FieldLabel>
                  <FieldDescription id={`${id}-approval-note`}>
                    {t(
                      'Future upstream samples will not change the approved message.'
                    )}
                  </FieldDescription>
                  <p className='bg-muted/50 max-h-48 overflow-auto rounded-md p-2 text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
                    {sample}
                  </p>
                  {errors.approved && (
                    <FieldError>
                      {t('Approve the fixed text before saving.')}
                    </FieldError>
                  )}
                </div>
              </Field>
            )}
            {mode === 'custom' && (
              <Field data-invalid={Boolean(errors.message)}>
                <FieldLabel htmlFor={`${id}-message`}>
                  {t('Message')}
                </FieldLabel>
                <Textarea
                  id={`${id}-message`}
                  disabled={props.saving}
                  aria-invalid={Boolean(errors.message)}
                  aria-describedby={
                    errors.message ? `${id}-message-error` : undefined
                  }
                  {...register('message')}
                />
                {errors.message && (
                  <FieldError id={`${id}-message-error`}>
                    {t('Enter a message between 1 and 500 characters.')}
                  </FieldError>
                )}
              </Field>
            )}
            {mode !== 'inherit' && (
              <Button
                type='submit'
                disabled={
                  !isDirty ||
                  !isValid ||
                  (mode === 'sample' && (!approved || !sampleAvailable)) ||
                  props.saving
                }
              >
                {t('Save changes')}
              </Button>
            )}
          </form>
        )}
        <UpstreamErrorPreview
          status={messageOnly ? undefined : previewStatus}
          message={previewMessage}
        />
        <p className='text-muted-foreground text-xs'>
          {t(
            'Task queries and streams that have already started only update the error message and keep the original response status.'
          )}
        </p>
        {saveError != null && (
          <Alert variant='destructive'>
            <AlertDescription>
              {getServerErrorMessage(
                saveError,
                t('Failed to update display rule')
              )}
            </AlertDescription>
          </Alert>
        )}
        <div className='flex flex-wrap gap-2'>
          {canRestore && (
            <Button
              variant='outline'
              disabled={props.saving}
              onClick={() => setConfirm({ mode: 'inherit' })}
            >
              {t('Restore original rules')}
            </Button>
          )}
          <Button
            variant='ghost'
            disabled={props.saving}
            onClick={props.onRefresh}
          >
            {t('Refresh')}
          </Button>
        </div>
      </div>
      <ConfirmDialog
        open={Boolean(confirm)}
        onOpenChange={(open) => {
          if (!open && !props.saving) setConfirm(undefined)
        }}
        title={
          confirm?.mode === 'inherit'
            ? t('Restore original rules')
            : t('Enable global error display')
        }
        desc={
          confirm?.mode === 'inherit'
            ? t('This error will use the original rules again.')
            : t(
                'All channels and models that match this error will show the approved message.'
              )
        }
        isLoading={props.saving}
        confirmText={t('Confirm')}
        handleConfirm={() => void saveConfirmedRule()}
      />
    </SettingsCard>
  )
}
