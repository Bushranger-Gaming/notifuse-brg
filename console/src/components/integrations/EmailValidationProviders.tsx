import React from 'react'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { faEnvelopeCircleCheck } from '@fortawesome/free-solid-svg-icons'
import { IntegrationType } from '../../services/api/types'

export interface EmailValidationProviderInfo {
  type: IntegrationType
  getIcon: (className?: string, size?: 'small' | 'large' | number) => React.ReactNode
}

/**
 * Reacher has no mark of its own to serve, so the integration is drawn with an icon rather than
 * an image. The size follows the same names and pixel counts the other providers' marks do:
 * a number is the height in pixels.
 *
 * There is no `name` here, unlike the other providers: the name is words, and words go through
 * Lingui at the place they are rendered, which a module-level constant cannot do.
 */
export const emailValidationProvider: EmailValidationProviderInfo = {
  type: 'email_validation',
  getIcon: (className = '', size: 'small' | 'large' | number = 'small') => {
    const height = typeof size === 'number' ? size : size === 'small' ? 12 : 18
    return (
      <FontAwesomeIcon
        icon={faEnvelopeCircleCheck}
        className={className}
        style={{ height, display: 'inline-block' }}
      />
    )
  }
}
