import { PRODUCT_LABEL, type Product } from '@/domain/vdcm'
import { cn } from '@/lib/cn'

/** The device's product type as a small chip. "vDCM" and "MEG" appear in the UI only here and in the Type control and filter. */
export function ProductBadge({ product, className }: { product: Product; className?: string }) {
  return (
    <span
      title={`Device type: ${PRODUCT_LABEL[product]}`}
      data-product={product}
      className={cn('rounded-chip border border-line px-1 text-data font-medium text-fg-2', className)}
    >
      {PRODUCT_LABEL[product]}
    </span>
  )
}
