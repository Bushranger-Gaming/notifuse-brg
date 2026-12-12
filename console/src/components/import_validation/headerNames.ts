/**
 * A column name as the import page compares it: without capitals, spaces, underscores, hyphens and
 * dots, and without a unit in brackets at the end ("Deposits ($)", "Deposits (A$)" and "deposits"
 * are one name).
 */
export function normalizeHeader(header: string): string {
  return header
    .replace(/\s*\([^()]*\)\s*$/, '')
    .toLowerCase()
    .replace(/[\s_.\-﻿]/g, '')
}
