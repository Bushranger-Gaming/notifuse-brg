/**
 * The columns of the archive export, as the CSV download of the Metabase model names them, and a
 * made-up person for each row (an address at example.test, never a real one). For tests and the
 * live QA.
 */
export const ARCHIVE_HEADERS = [
  'EmailNormalized', 'Email', 'EmailDomain', 'PrimaryBrand', 'FirstName', 'MiddleName', 'Surname', 'Gender',
  'DateOfBirth', 'AgeAtDataEnd', 'PhoneNumber', 'City', 'State', 'Postcode', 'CountryCode', 'Country', 'Language',
  'Currency', 'Accounts', 'Brands', 'OnBothBrands', 'Rr Accounts', 'Tp Accounts', 'Rr UserId', 'Tp UserId',
  'FirstRegisteredDt', 'FirstDepositDt', 'LastDepositDt', 'LastWithdrawDt', 'LastTransactionDt', 'LastPlayDt',
  'LastBonusDt', 'Deposits ($)', 'DepositCount', 'Deposits30d ($)', 'Deposits90d ($)', 'WithdrawalsNet ($)',
  'NetCash ($)', 'BonusGranted ($)', 'BonusCount', 'Ggr ($)', 'NGRApprox ($)', 'LifetimeWagered ($)', 'ActiveDays',
  'BalanceAtDataEnd ($)', 'Rr Deposits ($)', 'Tp Deposits ($)', 'Rr NetCash ($)', 'Tp NetCash ($)', 'Rr Ggr ($)',
  'Tp Ggr ($)', 'Rr VipTier', 'Tp VipTier', 'MaxVipPoints', 'LifecycleStage', 'NetCashBand', 'SelfExcludedEver',
  'IsSelfExcluded', 'SelfExclusionEndDate', 'AnyDisabled', 'AllDisabled', 'IsFlaggedForFraud', 'IsTestingUser',
  'IsDemoAccount', 'BonusIneligible', 'EmailConfirmed', 'PhoneConfirmed', 'UsedCard', 'UsedBankAccount', 'UsedCrypto',
  'EverOnVpn', 'Rr PaymentMethods', 'Tp PaymentMethods', 'Rr Affiliate', 'Tp Affiliate', 'Marketable'
]

/** The nine columns that leave people out, with the value that keeps a person in. */
export const ARCHIVE_KEEPS: Record<string, string> = {
  Marketable: 'true',
  AgeAtDataEnd: '34',
  AnyDisabled: 'false',
  AllDisabled: 'false',
  IsFlaggedForFraud: 'false',
  IsTestingUser: 'false',
  IsDemoAccount: 'false',
  SelfExcludedEver: 'false',
  IsSelfExcluded: 'false'
}

/**
 * Made-up people in the archive's columns. A person is clean (every leave-out column keeps them in)
 * unless `change(index)` says otherwise for some column; `change` can also set any other column.
 */
export function archiveRows(
  count: number,
  change: (index: number) => Partial<Record<string, string>> = () => ({})
): string[][] {
  return Array.from({ length: count }, (_, index) => {
    const n = String(index + 1).padStart(4, '0')
    const value: Record<string, string | undefined> = {
      EmailNormalized: `qa+arc${n}@example.test`,
      Email: `Qa+Arc${n}@Example.test`,
      EmailDomain: 'example.test',
      PrimaryBrand: 'Royal Reels',
      FirstName: 'Zoë',
      Surname: `Tester${n}`,
      PhoneNumber: '0400000000',
      State: 'QLD',
      Postcode: '4000',
      CountryCode: 'AU',
      Country: 'Australia',
      Language: 'English',
      Brands: 'Royal Reels',
      'Deposits ($)': '49,998.75',
      DepositCount: '12',
      Gender: 'F',
      DateOfBirth: '1990-01-01',
      'Rr UserId': `1000${n}`,
      'Rr PaymentMethods': 'card',
      'BalanceAtDataEnd ($)': '5.00',
      ...ARCHIVE_KEEPS,
      ...change(index)
    }
    return ARCHIVE_HEADERS.map((header) => value[header] ?? '')
  })
}
