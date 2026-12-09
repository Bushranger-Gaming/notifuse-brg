import { describe, it, expect } from 'vitest'
import { ALL_LISTS_CREDENTIAL_VARIABLES, findAllListsCredentialVariables } from './allListsCredential'

describe('findAllListsCredentialVariables', () => {
  it.each(ALL_LISTS_CREDENTIAL_VARIABLES)('finds %s where Liquid reads it', (name) => {
    expect(findAllListsCredentialVariables([`<a href="{{ ${name} }}">x</a>`])).toEqual([name])
    expect(findAllListsCredentialVariables([`{{${name}}}`])).toEqual([name])
    expect(findAllListsCredentialVariables([`{% assign u = ${name} %}`])).toEqual([name])
    expect(findAllListsCredentialVariables([`{{ ${name} | append: "?x=1" }}`])).toEqual([name])
  })

  it('names each variable once, sorted, across every piece of content', () => {
    expect(
      findAllListsCredentialVariables([
        '{{ tracking_optout_url }}',
        undefined,
        null,
        '{{ notification_center_url }} {{ notification_center_url }}',
        JSON.stringify({ content: '<a href="{{ confirm_subscription_url }}">c</a>' })
      ])
    ).toEqual(['confirm_subscription_url', 'notification_center_url', 'tracking_optout_url'])
  })

  it('names every variable one tag reads, not only the first', () => {
    expect(
      findAllListsCredentialVariables([
        '{% if notification_center_url or tracking_optout_url %}x{% endif %}',
        '{{ confirm_subscription_url | append: tracking_preferences_url }}'
      ])
    ).toEqual([
      'confirm_subscription_url',
      'notification_center_url',
      'tracking_optout_url',
      'tracking_preferences_url'
    ])
  })

  it('leaves the one-list unsubscribe link and ordinary variables alone', () => {
    expect(
      findAllListsCredentialVariables([
        '<a href="{{ unsubscribe_url }}">Unsubscribe</a> {{ oneclick_unsubscribe_url }} {{ contact.first_name }}'
      ])
    ).toEqual([])
  })

  it('does not take a mention outside Liquid, or a longer name, for a use', () => {
    expect(
      findAllListsCredentialVariables([
        'Our docs call it notification_center_url',
        '{{ notification_center_url_custom }} {{ my_confirm_subscription_url }}'
      ])
    ).toEqual([])
  })

  it('can be called again and again: the pattern keeps no position between calls', () => {
    const content = ['{{ notification_center_url }}']
    expect(findAllListsCredentialVariables(content)).toEqual(['notification_center_url'])
    expect(findAllListsCredentialVariables(content)).toEqual(['notification_center_url'])
  })
})
