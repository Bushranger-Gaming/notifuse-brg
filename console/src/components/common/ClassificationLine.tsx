import { Tag } from 'antd'
import { FolderOutlined } from '@ant-design/icons'

interface ClassificationLineProps {
  category?: string | null
  // The API sends null, not an empty list, for an item that never had tags
  tags?: string[] | null
  className?: string
}

/**
 * The category and tags of a list, broadcast, automation or notification, under its name.
 * The category is one plain tag with a folder before it and the tags are plain tags, so the
 * two cannot run together as one sentence ("Marketing vip promo"), and neither borrows a
 * colour that means something else on the page. Nothing renders when there is neither.
 */
export function ClassificationLine({ category, tags, className = '' }: ClassificationLineProps) {
  const tagList = tags ?? []
  if (!category && tagList.length === 0) return null
  return (
    <div
      className={`flex flex-wrap items-center gap-1 text-xs font-normal ${className}`}
      data-testid="classification-line"
    >
      {category && (
        <Tag className="m-0" icon={<FolderOutlined />} data-testid="classification-category">
          {category}
        </Tag>
      )}
      {tagList.map((tag) => (
        <Tag key={tag} className="m-0" data-testid="classification-tag">
          {tag}
        </Tag>
      ))}
    </div>
  )
}
