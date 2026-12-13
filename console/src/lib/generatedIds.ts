import { ApiError } from '../services/api/errors'
import { truncateIdentifier } from '../utils/identifiers'

/** The server's limits: letters and digits only, 32 at most. */
const LIST_ID_MAX_LENGTH = 32
const LIST_ID_TAIL = 6

/**
 * An id for a new list, made from its name: nobody types one. It ends in random characters, as the
 * name alone can be taken already, also by a deleted list, whose id nobody sees, or hold no letter
 * the server accepts (a Thai or a Greek name).
 */
export function newListId(name: string): string {
  const base = name
    .normalize('NFKD')
    .toLowerCase()
    .replace(/[^a-z0-9]/g, '')
    .slice(0, LIST_ID_MAX_LENGTH - LIST_ID_TAIL)
  const tail = Array.from(crypto.getRandomValues(new Uint8Array(LIST_ID_TAIL)), (byte) =>
    (byte % 36).toString(36)
  ).join('')
  return `${base || 'list'}${tail}`
}

/** How many ids are tried before the server's own answer is shown. */
const MAX_ID_ATTEMPTS = 25

const isIdTaken = (error: unknown): boolean =>
  error instanceof ApiError && error.status === 400 && /^template id (already exists|belongs to a deleted)/i.test(error.message)

/**
 * Creates something under the id made from its name and, when the server says that id is taken (a
 * deleted template keeps its own), under the same id with -2, -3 and so on.
 */
export async function createUnderFreeId<T>(
  id: string,
  maxLength: number,
  create: (id: string) => Promise<T>
): Promise<T> {
  for (let attempt = 1; ; attempt++) {
    const suffix = attempt === 1 ? '' : `-${attempt}`
    try {
      return await create(`${truncateIdentifier(id, maxLength - suffix.length)}${suffix}`)
    } catch (error) {
      if (!isIdTaken(error) || attempt >= MAX_ID_ATTEMPTS) throw error
    }
  }
}
