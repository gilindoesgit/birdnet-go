<script lang="ts">
  import { t, getLocale, type TranslationKey } from '$lib/i18n';
  import { getLocalDateString, parseLocalDateString } from '$lib/utils/date';
  import { downloadBlob } from '$lib/utils/fileHelpers';
  import { formatNumber, formatDate, formatDateTime } from '$lib/utils/formatters';
  import { loggers } from '$lib/utils/logger';
  import { getStoredValue, setStoredValue } from '$lib/utils/storage';
  import { buildAppUrl } from '$lib/utils/urlHelpers';
  import { localizeSpeciesName } from '$lib/utils/speciesDisplay';
  import {
    getAllAboutBirdsUrl,
    getWikipediaUrl,
    hasSpeciesReferenceName,
  } from '$lib/utils/speciesLinks';
  import { buildSpeciesSearchUrl } from '$lib/utils/detectionUrls';
  import { handleBirdImageError } from '$lib/desktop/components/ui/image-utils';
  import { handleAppLinkClick } from '$lib/stores/navigation.svelte';
  import { useMediaQuery } from '$lib/utils/mediaQuery.svelte';
  import { Bird, ExternalLink, Gauge, Gem, Sparkles } from '@lucide/svelte';
  import { onMount, onDestroy } from 'svelte';
  import SortableHeader from '$lib/desktop/components/ui/SortableHeader.svelte';
  import { sortAnnouncement } from '$lib/utils/sortAnnouncement';
  import SpeciesFilterForm from '../components/forms/SpeciesFilterForm.svelte';
  import SpeciesDetailModal from '../components/modals/SpeciesDetailModal.svelte';
  import SpeciesCard from '../components/ui/SpeciesCard.svelte';
  import SpeciesCardMobile from '../components/ui/SpeciesCardMobile.svelte';
  import StatCard from '../components/ui/StatCard.svelte';

  const logger = loggers.analytics;

  // Type definitions
  interface SpeciesFilters {
    timePeriod: 'all' | 'today' | 'week' | 'month' | '90days' | 'year' | 'custom';
    startDate: string;
    endDate: string;
    sortOrder:
      | 'count_desc'
      | 'count_asc'
      | 'name_asc'
      | 'name_desc'
      | 'first_seen_desc'
      | 'first_seen_asc'
      | 'last_seen_desc'
      | 'last_seen_asc'
      | 'confidence_desc'
      | 'confidence_asc'
      | 'max_confidence_desc'
      | 'max_confidence_asc';
    searchTerm: string;
  }

  type SortOrder = SpeciesFilters['sortOrder'];

  interface SpeciesData {
    common_name: string;
    scientific_name: string;
    count: number;
    avg_confidence: number;
    max_confidence: number;
    first_heard: string;
    last_heard: string;
    thumbnail_url?: string;
  }

  type ViewMode = 'grid' | 'list';

  // A species row paired with the visitor-localized common name, used inside
  // filteredSpecies for search + name-sort so they match what the user sees.
  interface LocalizedRow {
    species: SpeciesData;
    displayName: string;
  }

  // Narrower than the other columns: the max-confidence cell content is always a
  // short "100.0%" string, so the default auto-layout share was mostly empty
  // space. Wide enough to still fit the "Max Confidence" label + sort chevron on
  // one line.
  const MAX_CONFIDENCE_COLUMN_WIDTH = '140px';

  // Shown in place of a value the page cannot compute, e.g. the rarest species
  // before a station location is configured.
  const EM_DASH = '\u2014';

  // Width from which the desktop grid/table replace the phone cards: Tailwind's
  // `sm` breakpoint, which the layouts and the view toggle are styled around.
  const WIDE_VIEWPORT_QUERY = '(min-width: 640px)';

  // Species name defaults to ascending (A→Z); every other column defaults to
  // descending (most/highest/most recent first) on first click.
  const SORTABLE_COLUMNS: {
    field: string;
    labelKey: TranslationKey;
    asc: SortOrder;
    desc: SortOrder;
    width?: string;
  }[] = [
    {
      field: 'species',
      labelKey: 'analytics.species.headers.species',
      asc: 'name_asc',
      desc: 'name_desc',
    },
    {
      field: 'count',
      labelKey: 'analytics.species.headers.detections',
      asc: 'count_asc',
      desc: 'count_desc',
    },
    {
      field: 'avg_confidence',
      labelKey: 'analytics.species.headers.avgConfidence',
      asc: 'confidence_asc',
      desc: 'confidence_desc',
    },
    {
      field: 'max_confidence',
      labelKey: 'analytics.species.headers.maxConfidence',
      asc: 'max_confidence_asc',
      desc: 'max_confidence_desc',
      width: MAX_CONFIDENCE_COLUMN_WIDTH,
    },
    {
      field: 'first_seen',
      labelKey: 'analytics.species.headers.firstDetected',
      asc: 'first_seen_asc',
      desc: 'first_seen_desc',
    },
    {
      field: 'last_seen',
      labelKey: 'analytics.species.headers.lastDetected',
      asc: 'last_seen_asc',
      desc: 'last_seen_desc',
    },
  ];

  // Default sort and persistence (survives a page refresh).
  const DEFAULT_SORT_ORDER: SortOrder = 'count_desc';
  const SORT_STORAGE_KEY = 'analytics.species.sortOrder';
  // Only the species-name column defaults to ascending (A→Z) on first click.
  const SPECIES_COLUMN_FIELD = 'species';
  const VALID_SORT_ORDERS: Set<string> = new Set<string>(
    SORTABLE_COLUMNS.flatMap(column => [column.asc, column.desc])
  );

  function isSortOrder(value: unknown): value is SortOrder {
    return typeof value === 'string' && VALID_SORT_ORDERS.has(value);
  }

  let isLoading = $state<boolean>(true);
  let speciesData = $state<SpeciesData[]>([]);
  // Debounced copy of filters.searchTerm that actually drives filtering; the raw
  // filters.searchTerm stays live for the input box and the "filtered" badge.
  let debouncedSearchTerm = $state<string>('');
  let viewMode = $state<ViewMode>('grid');
  let selectedSpecies = $state<SpeciesData | null>(null);
  let showDetailModal = $state(false);

  // Read once so both filters and the applied-sort indicator start at the same persisted value.
  const restoredSortOrder = getStoredValue<SortOrder>(
    SORT_STORAGE_KEY,
    DEFAULT_SORT_ORDER,
    isSortOrder
  );

  let filters = $state<SpeciesFilters>({
    timePeriod: 'all',
    startDate: '',
    endDate: '',
    sortOrder: restoredSortOrder,
    searchTerm: '',
  });

  // Tracks the sort order that is actually applied to the table. Only the
  // explicit commit points (header click in handleSort, Apply Filters/mount/reset
  // via fetchData) update it; the filteredSpecies $derived sorts from it. This
  // keeps a pending dropdown change (filters.sortOrder) from reordering the table
  // until the user commits it, so an unrelated rerender never applies it early.
  let appliedSortOrder = $state<SortOrder>(restoredSortOrder);

  // Active column + direction for the header indicators, derived from the
  // applied sort (not the pending dropdown selection).
  let activeColumn = $derived(
    SORTABLE_COLUMNS.find(
      column => column.asc === appliedSortOrder || column.desc === appliedSortOrder
    )
  );
  let sortField = $derived(activeColumn?.field ?? '');
  let sortDirection: 'asc' | 'desc' = $derived(
    activeColumn?.desc === appliedSortOrder ? 'desc' : 'asc'
  );

  // Announced once per sort, from the handler, so first render says nothing
  let sortStatus = $state('');

  // Clicking a header: re-clicking the active column toggles direction; a new
  // column starts at its default (ascending for species name, descending else).
  function handleSort(field: string) {
    const column = SORTABLE_COLUMNS.find(c => c.field === field);
    if (!column) return;
    const next =
      sortField === field
        ? appliedSortOrder === column.asc
          ? column.desc
          : column.asc
        : field === SPECIES_COLUMN_FIELD
          ? column.asc
          : column.desc;
    filters.sortOrder = next;
    appliedSortOrder = next;
    setStoredValue<SortOrder>(SORT_STORAGE_KEY, next);
    // filteredSpecies is $derived and re-sorts automatically on appliedSortOrder.
    // Nothing is sorted while no rows are shown, so there is nothing to announce
    if (filteredSpecies.length === 0) return;
    sortStatus = sortAnnouncement(t(column.labelKey), next === column.asc ? 'asc' : 'desc');
  }

  // Set default dates on mount
  // Occurrence scores from the BirdNET range filter, keyed by scientific name: the
  // model's estimate of how likely each species is at the station's location in the
  // current week. This answers "unusual for this area", which is a different
  // question from "few detections here".
  // Two indexes, because the geomodel ships older taxonomy than the detection
  // database: it still files Cooper's Hawk under Accipiter cooperii while
  // detections record Astur cooperii, and Hairy Woodpecker under Dryobates
  // villosus against Leuconotopicus villosus. A scientific-name-only join drops
  // those silently - real, and sometimes genuinely rare, birds. The score rows
  // carry a "<scientific>_<common>" label, so the common name bridges the gap.
  interface OccurrenceScores {
    byScientificName: Map<string, number>;
    byCommonName: Map<string, number>;
  }
  let occurrenceScores = $state<OccurrenceScores | null>(null);
  let locationConfigured = $state<boolean | null>(null);
  let isLoadingScores = $state(true);

  // Fetched once per page load, not per filter change: the scores depend on the
  // station location and the calendar week, neither of which the filter form can
  // change. The payload covers every species the geomodel knows (~6.5k rows, a few
  // hundred KB gzipped), so refetching it on each Apply would be pure waste.
  // names=false drops localized common names, which this page resolves itself.
  async function fetchOccurrenceScores() {
    try {
      const statusResponse = await fetch(buildAppUrl('/api/v2/range/status'));
      if (!statusResponse.ok) {
        throw new Error(`Server responded with ${statusResponse.status}`);
      }
      const status: { locationConfigured?: boolean } = await statusResponse.json();
      locationConfigured = status.locationConfigured === true;

      // With no station location the geomodel scores describe the wrong place
      // entirely - an unset latitude/longitude of 0,0 sits in the Gulf of Guinea -
      // so skip the large fetch and let the card say why it cannot rank rarity.
      if (!locationConfigured) return;

      const response = await fetch(buildAppUrl('/api/v2/range/species/scores?names=false'));
      if (!response.ok) {
        throw new Error(`Server responded with ${response.status}`);
      }
      const payload: { species?: { label?: string; scientificName: string; score: number }[] } =
        await response.json();
      const byScientificName = new Map<string, number>();
      const byCommonName = new Map<string, number>();
      for (const entry of payload.species ?? []) {
        byScientificName.set(entry.scientificName, entry.score);
        const label = entry.label ?? '';
        const separator = label.indexOf('_');
        if (separator > 0) {
          byCommonName.set(label.slice(separator + 1), entry.score);
        }
      }
      occurrenceScores = { byScientificName, byCommonName };
    } catch (error) {
      logger.error('Error fetching range filter occurrence scores:', error);
      occurrenceScores = null;
    } finally {
      isLoadingScores = false;
    }
  }

  onMount(() => {
    const today = new Date();
    const lastMonth = new Date();
    lastMonth.setDate(today.getDate() - 30);

    filters.endDate = formatDateForInput(today);
    filters.startDate = formatDateForInput(lastMonth);

    // Fetch initial data
    fetchData();
    fetchOccurrenceScores();
  });

  function formatDateForInput(date: Date): string {
    return getLocalDateString(date);
  }

  function formatPercentage(value: number): string {
    return (value * 100).toFixed(1) + '%';
  }

  // Guards fetchData against out-of-order responses: when filters change in quick
  // succession, a slow earlier request must not overwrite the results (or clear the
  // loading flag) of a newer one.
  let fetchSeq = 0;

  async function fetchData() {
    const currentSeq = ++fetchSeq;
    isLoading = true;
    // Apply Filters (and mount/reset) commit the pending dropdown selection.
    appliedSortOrder = filters.sortOrder;
    // The commit can restore a different sort (Reset); drop the old sort message so the next
    // identical sort is a new text for the live region
    sortStatus = '';
    setStoredValue<SortOrder>(SORT_STORAGE_KEY, filters.sortOrder);
    // Commit the search term immediately too, cancelling any pending debounce so
    // a just-typed term is not re-applied a moment later.
    clearTimeout(searchDebounce);
    debouncedSearchTerm = filters.searchTerm;

    try {
      // Determine date range based on time period
      let startDate, endDate;
      const today = new Date();

      switch (filters.timePeriod) {
        case 'today':
          startDate = formatDateForInput(today);
          endDate = startDate;
          break;
        case 'week':
          endDate = formatDateForInput(today);
          startDate = formatDateForInput(new Date(today.getTime() - 6 * 24 * 60 * 60 * 1000));
          break;
        case 'month':
          endDate = formatDateForInput(today);
          startDate = formatDateForInput(new Date(today.getTime() - 29 * 24 * 60 * 60 * 1000));
          break;
        case '90days':
          endDate = formatDateForInput(today);
          startDate = formatDateForInput(new Date(today.getTime() - 89 * 24 * 60 * 60 * 1000));
          break;
        case 'year':
          endDate = formatDateForInput(today);
          startDate = formatDateForInput(new Date(today.getTime() - 364 * 24 * 60 * 60 * 1000));
          break;
        case 'custom':
          startDate = filters.startDate;
          endDate = filters.endDate;
          break;
        case 'all':
        default:
          startDate = null;
          endDate = null;
          break;
      }

      // Build query parameters
      const params = new URLSearchParams();
      if (startDate) params.set('start_date', startDate);
      if (endDate) params.set('end_date', endDate);

      // Fetch species summary data
      const response = await fetch(
        buildAppUrl(`/api/v2/analytics/species/summary?${params.toString()}`)
      );

      if (!response.ok) {
        throw new Error(`Server responded with ${response.status}`);
      }

      const rawSpecies: SpeciesData[] = await response.json();
      // A newer fetchData superseded this request; drop its now-stale response.
      if (currentSeq !== fetchSeq) return;
      // Backend returns relative URLs (e.g. /api/v2/media/image/...). Run them
      // through buildAppUrl so they include the configured base path (e.g.
      // /birdnet, HA Ingress token) before they end up in <img src=...>.
      speciesData = rawSpecies.map(species =>
        species.thumbnail_url
          ? { ...species, thumbnail_url: buildAppUrl(species.thumbnail_url) }
          : species
      );
    } catch (error) {
      // Ignore a stale request's failure so it cannot blank out fresher results.
      if (currentSeq !== fetchSeq) return;
      logger.error('Error fetching species data:', error);
      speciesData = [];
    } finally {
      // Only the latest request owns the loading flag.
      if (currentSeq === fetchSeq) isLoading = false;
    }
  }

  function makeDateComparator(field: 'first_heard' | 'last_heard', ascending: boolean) {
    return (a: LocalizedRow, b: LocalizedRow) => {
      // eslint-disable-next-line security/detect-object-injection
      const da = parseLocalDateString(a.species[field]);
      // eslint-disable-next-line security/detect-object-injection
      const db = parseLocalDateString(b.species[field]);
      // Sort invalid/missing dates consistently to the end so the comparator
      // stays transitive (returning 0 for any null pair would break sort order).
      if (!da && !db) return 0;
      if (!da) return 1;
      if (!db) return -1;
      return ascending ? da.getTime() - db.getTime() : db.getTime() - da.getTime();
    };
  }

  // Only the layout that is on screen is mounted. Both the phone cards and the
  // desktop grid/table used to be built, one hidden with `sm:hidden`, so every
  // species was rendered twice: two components and two thumbnail requests per
  // species, half of them for markup nobody could see. The breakpoint matches
  // the `sm:` one the layouts and the view toggle use.
  const isWideViewport = useMediaQuery(WIDE_VIEWPORT_QUERY);

  // Stable {#each} key per species row. Keying by index made every search
  // keystroke or sort change shift the keys and rebuild every card; keying by
  // the row's identity lets Svelte move existing cards instead. The scientific
  // name is unique in practice (both datastores group the summary by it), but
  // the v2 datastore strips legacy "Scientific_Common" labels after grouping,
  // so two rows could share a name; a duplicate key would throw, so repeats get
  // an ordinal suffix. Keys are assigned per fetch, so filtering and sorting
  // never change them.
  let speciesKeys = $derived.by(() => {
    const keys = new Map<SpeciesData, string>();
    const seen = new Map<string, number>();
    for (const species of speciesData) {
      const occurrence = (seen.get(species.scientific_name) ?? 0) + 1;
      seen.set(species.scientific_name, occurrence);
      keys.set(
        species,
        occurrence === 1 ? species.scientific_name : `${species.scientific_name}#${occurrence}`
      );
    }
    return keys;
  });

  // Filtered + sorted rows for display. Search and name-sort operate on the
  // visitor-localized common name (displayName) so they match what the user
  // sees, while scientific name and the server common name stay searchable too.
  // Because localizeSpeciesName reads the species-dictionary $state, this
  // $derived re-runs when the dictionary loads or the locale changes - so the
  // page no longer needs an imperative applyFilters(). Sorting uses the
  // committed appliedSortOrder, never the pending filters.sortOrder dropdown.
  let filteredSpecies = $derived.by<SpeciesData[]>(() => {
    // Read the locale once for the name comparators below (avoids an O(n log n)
    // getLocale() per comparison). The locale/dictionary dependency is already
    // tracked via localizeSpeciesName, so this still re-runs on a locale switch.
    const locale = getLocale();
    // localize once per row; reused for search + sort below (small dataset: one
    // row per detected species, so a per-row Map lookup is negligible).
    const rows: LocalizedRow[] = speciesData.map(species => ({
      species,
      displayName: localizeSpeciesName(species.scientific_name, species.common_name),
    }));

    const searchLower = debouncedSearchTerm.trim().toLowerCase();
    const filtered = searchLower
      ? rows.filter(
          ({ species, displayName }) =>
            displayName.toLowerCase().includes(searchLower) ||
            species.common_name.toLowerCase().includes(searchLower) ||
            species.scientific_name.toLowerCase().includes(searchLower)
        )
      : rows;

    switch (appliedSortOrder) {
      case 'count_desc':
        filtered.sort((a, b) => b.species.count - a.species.count);
        break;
      case 'count_asc':
        filtered.sort((a, b) => a.species.count - b.species.count);
        break;
      case 'name_asc':
        filtered.sort((a, b) => a.displayName.localeCompare(b.displayName, locale));
        break;
      case 'name_desc':
        filtered.sort((a, b) => b.displayName.localeCompare(a.displayName, locale));
        break;
      case 'first_seen_desc':
        filtered.sort(makeDateComparator('first_heard', false));
        break;
      case 'first_seen_asc':
        filtered.sort(makeDateComparator('first_heard', true));
        break;
      case 'last_seen_desc':
        filtered.sort(makeDateComparator('last_heard', false));
        break;
      case 'last_seen_asc':
        filtered.sort(makeDateComparator('last_heard', true));
        break;
      case 'confidence_desc':
        filtered.sort((a, b) => b.species.avg_confidence - a.species.avg_confidence);
        break;
      case 'confidence_asc':
        filtered.sort((a, b) => a.species.avg_confidence - b.species.avg_confidence);
        break;
      case 'max_confidence_desc':
        filtered.sort((a, b) => b.species.max_confidence - a.species.max_confidence);
        break;
      case 'max_confidence_asc':
        filtered.sort((a, b) => a.species.max_confidence - b.species.max_confidence);
        break;
      default: {
        // Exhaustiveness guard: adding a SortOrder value without a case is a compile error.
        const _exhaustive: never = appliedSortOrder;
        void _exhaustive;
      }
    }

    return filtered.map(row => row.species);
  });

  // Clear the sort message when no species are shown (no data, a search with no matches), so
  // rows returning later do not announce a sort the user did not just make
  $effect(() => {
    if (filteredSpecies.length === 0) sortStatus = '';
  });

  function getFilteredCount(): number {
    return filteredSpecies.length;
  }

  function getTotalSpeciesCount(): number {
    return speciesData.length;
  }

  function getTotalDetections(): number {
    return speciesData.reduce((sum, species) => sum + species.count, 0);
  }

  function getTotalDetectionsText(): string {
    const total = getTotalDetections();
    return `${formatNumber(total)} ${t('analytics.stats.detections')}`;
  }

  function getAverageConfidence(): string {
    if (speciesData.length === 0) return '0%';
    const totalWeighted = speciesData.reduce(
      (sum, species) => sum + species.avg_confidence * species.count,
      0
    );
    const totalCount = getTotalDetections();
    if (totalCount === 0) return '0%';
    return ((totalWeighted / totalCount) * 100).toFixed(1) + '%';
  }

  // Newest species = the latest first_heard, i.e. the most recent addition to the
  // station's list. Rows whose first_heard will not parse are skipped so a bad
  // date cannot win the comparison. Like the totals beside it this reads the
  // unfiltered speciesData, so the box describes the loaded period, not the
  // in-page search.
  let newestSpecies = $derived.by<SpeciesData | null>(() => {
    let newest: SpeciesData | null = null;
    let newestTime = Number.NEGATIVE_INFINITY;
    for (const species of speciesData) {
      const heard = parseLocalDateString(species.first_heard);
      if (!heard) continue;
      const time = heard.getTime();
      if (time > newestTime) {
        newestTime = time;
        newest = species;
      }
    }
    return newest;
  });

  // Rarest species = the detected species the range filter rates least likely at
  // the station's location this week - "unusual for this area" rather than "few
  // detections here", which is what the detection count already says. Species the
  // geomodel does not cover at all (the always-active secondary models, e.g. bats
  // and Perch, which the scores endpoint documents as excluded) carry no score:
  // they are unknown rather than unlikely, so they are skipped instead of
  // permanently winning the card.
  let rarest = $derived.by<{ species: SpeciesData; score: number } | null>(() => {
    const scores = occurrenceScores;
    if (!scores) return null;
    let found: { species: SpeciesData; score: number } | null = null;
    for (const species of speciesData) {
      const score =
        scores.byScientificName.get(species.scientific_name) ??
        scores.byCommonName.get(species.common_name);
      if (score === undefined) continue;
      if (!found || score < found.score) found = { species, score };
    }
    return found;
  });

  // Scores run 0-1 and the interesting ones are tiny, so a plain one-decimal
  // percentage would render the rarest species as "0.0% chance" - technically
  // rounded, but it reads as "no chance" and hides the ranking the card just made.
  function formatOccurrenceChance(score: number): string {
    const percent = score * 100;
    if (percent > 0 && percent < 0.1) return '<0.1%';
    return formatPercentage(score);
  }

  // The card must never just go blank: an unranked state says which of the two
  // reasons applies - no station location, or a location but no scored species
  // among those detected.
  let rarestSubtitle = $derived.by<string>(() => {
    if (locationConfigured === false) return t('analytics.stats.locationNotSet');
    if (rarest)
      return t('analytics.stats.occurrenceChance', {
        percent: formatOccurrenceChance(rarest.score),
      });
    if (!isLoadingScores && occurrenceScores) return t('analytics.stats.noRankedSpecies');
    return '';
  });

  // Shared by the two species-name boxes: the localized name, or a dash when the
  // period has no species at all.
  function speciesBoxValue(species: SpeciesData | null): string {
    if (!species) return t('analytics.stats.none');
    return localizeSpeciesName(species.scientific_name, species.common_name);
  }

  function resetFilters() {
    filters.timePeriod = 'all';
    filters.sortOrder = DEFAULT_SORT_ORDER;
    // fetchData() below commits and persists the reset sort order (single commit point).
    filters.searchTerm = '';

    const today = new Date();
    const lastMonth = new Date();
    lastMonth.setDate(today.getDate() - 30);

    filters.endDate = formatDateForInput(today);
    filters.startDate = formatDateForInput(lastMonth);

    fetchData();
  }

  function exportData() {
    // Generate CSV content
    const headers = [
      'Common Name',
      'Scientific Name',
      'Count',
      'Avg Confidence',
      'Max Confidence',
      'First Detected',
      'Last Detected',
    ];
    // Export stays canonical (server-locale common name + scientific name) so the
    // CSV is locale-stable and re-importable; do not substitute the localized name.
    const rows = filteredSpecies.map(species => [
      species.common_name,
      species.scientific_name,
      species.count,
      (species.avg_confidence * 100).toFixed(1) + '%',
      (species.max_confidence * 100).toFixed(1) + '%',
      species.first_heard ? formatDateTime(species.first_heard) : '',
      species.last_heard ? formatDateTime(species.last_heard) : '',
    ]);

    // Create CSV string
    const csvContent = [
      headers.join(','),
      ...rows.map(row => row.map(cell => `"${cell}"`).join(',')),
    ].join('\n');

    // Create and download file
    const blob = new Blob([csvContent], { type: 'text/csv;charset=utf-8;' });
    downloadBlob(blob, `birdnet-species-${getLocalDateString()}.csv`);
  }

  let searchDebounce: ReturnType<typeof setTimeout> | undefined;

  // Cancel a pending debounce timer when the page unmounts so it can't fire
  // (and write state) after the component is gone.
  onDestroy(() => clearTimeout(searchDebounce));

  function handleSearchInput(e: Event): void {
    const target = e.target as HTMLInputElement;
    // Keep filters.searchTerm live (input box + "filtered" badge), but debounce
    // committing it to debouncedSearchTerm, which the filteredSpecies $derived reads.
    filters.searchTerm = target.value;
    clearTimeout(searchDebounce);
    searchDebounce = setTimeout(() => {
      debouncedSearchTerm = filters.searchTerm;
    }, 300);
  }

  function handleSpeciesClick(species: SpeciesData) {
    selectedSpecies = species;
    showDetailModal = true;
  }

  function handleCloseDetailModal() {
    showDetailModal = false;
    selectedSpecies = null;
  }
</script>

<div class="col-span-12 space-y-4" role="region" aria-label={t('analytics.species.title')}>
  <!-- No page-header card: the shell's title bar already names this page, and a
       second "Species" heading directly under "Analytics - Species" only repeated
       it. The wrapper's aria-label still gives the region its accessible name. -->

  <!-- Summary Stats Cards - same four-across grid the Summary view uses. -->
  <div class="grid gap-4 summary-cards-grid">
    <!-- Total Species Card -->
    <StatCard
      title={t('analytics.stats.totalSpecies')}
      value={getTotalSpeciesCount()}
      subtitle={getTotalDetectionsText()}
      iconClassName="bg-[var(--color-primary)]/20"
      {isLoading}
    >
      {#snippet icon()}
        <Bird class="h-6 w-6 text-[var(--text-primary)]" aria-hidden="true" />
      {/snippet}
    </StatCard>

    <!-- Average Confidence Card -->
    <StatCard
      title={t('analytics.stats.avgConfidence')}
      value={getAverageConfidence()}
      subtitle={t('analytics.stats.overallAverage')}
      iconClassName="bg-[var(--color-secondary)]/20"
      {isLoading}
    >
      {#snippet icon()}
        <Gauge class="h-6 w-6 text-[var(--color-secondary)]" aria-hidden="true" />
      {/snippet}
    </StatCard>

    <!-- Newest Species Card -->
    <StatCard
      title={t('analytics.stats.newestSpecies')}
      value={speciesBoxValue(newestSpecies)}
      subtitle={newestSpecies
        ? t('analytics.stats.firstHeard', { date: formatDate(newestSpecies.first_heard) })
        : ''}
      iconClassName="bg-[var(--color-accent)]/20"
      valueClassName="text-lg truncate max-w-[150px]"
      {isLoading}
    >
      {#snippet icon()}
        <Sparkles class="h-6 w-6 text-[var(--color-accent)]" aria-hidden="true" />
      {/snippet}
    </StatCard>

    <!-- Rarest Species Card -->
    <StatCard
      title={t('analytics.stats.rarestSpecies')}
      value={rarest ? speciesBoxValue(rarest.species) : EM_DASH}
      subtitle={rarestSubtitle}
      iconClassName="bg-[var(--color-success)]/20"
      valueClassName="text-lg truncate max-w-[150px]"
      isLoading={isLoading || isLoadingScores}
    >
      {#snippet icon()}
        <Gem class="h-6 w-6 text-[var(--text-success)]" aria-hidden="true" />
      {/snippet}
    </StatCard>
  </div>

  <!-- Filter Controls -->
  <SpeciesFilterForm
    bind:filters
    {isLoading}
    filteredCount={getFilteredCount()}
    onSubmit={fetchData}
    onReset={resetFilters}
    onExport={exportData}
    onSearchInput={handleSearchInput}
  />

  <!-- Species Grid/List -->
  <div class="card bg-[var(--color-base-100)] shadow-xs">
    <div class="card-body card-padding">
      <!-- View Toggle -->
      <div class="flex justify-between items-center mb-4">
        <h2 class="card-title">{t('analytics.species.speciesList')}</h2>
        <p role="status" class="sr-only">{sortStatus}</p>
        <div class="join hidden sm:flex">
          <button
            class="btn btn-sm join-item"
            class:btn-active={viewMode === 'grid'}
            onclick={() => (viewMode = 'grid')}
            aria-label={t('analytics.species.switchToGrid')}
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              class="h-4 w-4"
              viewBox="0 0 20 20"
              fill="currentColor"
            >
              <path
                d="M5 3a2 2 0 00-2 2v2a2 2 0 002 2h2a2 2 0 002-2V5a2 2 0 00-2-2H5zM5 11a2 2 0 00-2 2v2a2 2 0 002 2h2a2 2 0 002-2v-2a2 2 0 00-2-2H5zM11 5a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2V5zM13 11a2 2 0 00-2 2v2a2 2 0 002 2h2a2 2 0 002-2v-2a2 2 0 00-2-2h-2z"
              />
            </svg>
          </button>
          <button
            class="btn btn-sm join-item"
            class:btn-active={viewMode === 'list'}
            onclick={() => (viewMode = 'list')}
            aria-label={t('analytics.species.switchToList')}
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              class="h-4 w-4"
              viewBox="0 0 20 20"
              fill="currentColor"
            >
              <path
                fill-rule="evenodd"
                d="M3 4a1 1 0 011-1h12a1 1 0 110 2H4a1 1 0 01-1-1zm0 4a1 1 0 011-1h12a1 1 0 110 2H4a1 1 0 01-1-1zm0 4a1 1 0 011-1h12a1 1 0 110 2H4a1 1 0 01-1-1zm0 4a1 1 0 011-1h12a1 1 0 110 2H4a1 1 0 01-1-1z"
                clip-rule="evenodd"
              />
            </svg>
          </button>
        </div>
      </div>

      <!-- Loading State -->
      {#if isLoading}
        <div class="flex justify-center items-center p-8">
          <span class="loading loading-spinner loading-lg text-[var(--text-primary)]"></span>
        </div>
      {/if}

      <!-- Grid View: only the layout on screen is mounted -->
      {#if !isLoading && viewMode === 'grid' && filteredSpecies.length > 0}
        {#if isWideViewport.matches}
          <div class="species-grid">
            {#each filteredSpecies as species (speciesKeys.get(species))}
              <SpeciesCard {species} />
            {/each}
          </div>
        {:else}
          <!-- Narrow viewports: compact list -->
          <div class="space-y-2">
            {#each filteredSpecies as species (speciesKeys.get(species))}
              <SpeciesCardMobile {species} variant="compact" onClick={handleSpeciesClick} />
            {/each}
          </div>
        {/if}
      {/if}

      <!-- List View -->
      {#if !isLoading && viewMode === 'list'}
        {#if isWideViewport.matches}
          <div class="overflow-x-auto">
            <table class="table w-full">
              <caption class="sr-only">{t('analytics.species.speciesList')}</caption>
              <thead>
                <tr>
                  {#each SORTABLE_COLUMNS as { field, labelKey, width } (field)}
                    <SortableHeader
                      label={t(labelKey)}
                      {field}
                      activeField={sortField}
                      direction={sortDirection}
                      onSort={handleSort}
                      {width}
                    />
                    {#if field === SPECIES_COLUMN_FIELD}
                      <!-- Not sortable: just the external reference-site icons, kept out
                         of the species cell so it can be one clickable link to the
                         species' filtered detections without nesting anchors. -->
                      <th scope="col">
                        <span class="sr-only">{t('analytics.species.headers.links')}</span>
                      </th>
                    {/if}
                  {/each}
                </tr>
              </thead>
              <tbody>
                {#each filteredSpecies as species, index (speciesKeys.get(species))}
                  {@const displayName = localizeSpeciesName(
                    species.scientific_name,
                    species.common_name
                  )}
                  <tr
                    class={index % 2 === 0
                      ? 'bg-[var(--color-base-100)]'
                      : 'bg-[var(--color-base-200)]'}
                  >
                    <td>
                      <a
                        href={buildSpeciesSearchUrl(species.scientific_name)}
                        onclick={handleAppLinkClick}
                        class="flex items-center gap-3 hover:opacity-80 transition-opacity"
                        aria-label={t('analytics.species.viewDetections', { species: displayName })}
                        title={t('analytics.species.viewDetections', { species: displayName })}
                      >
                        <div class="avatar">
                          <div class="mask mask-squircle w-12 h-12 bg-[var(--color-base-300)]">
                            {#if species.thumbnail_url}
                              <img
                                src={species.thumbnail_url}
                                alt={displayName}
                                class="h-full w-full object-cover"
                                loading="lazy"
                                decoding="async"
                                onerror={handleBirdImageError}
                              />
                            {/if}
                          </div>
                        </div>
                        <div>
                          <div class="font-bold sp-species-name">{displayName}</div>
                          <div class="text-sm opacity-50 italic">{species.scientific_name}</div>
                        </div>
                      </a>
                    </td>
                    <td>
                      <div class="flex items-center gap-1">
                        {#if hasSpeciesReferenceName(species.common_name)}
                          <a
                            href={getAllAboutBirdsUrl(species.common_name)}
                            target="_blank"
                            rel="noopener noreferrer"
                            class="btn btn-ghost btn-sm btn-square"
                            aria-label={`${t('analytics.species.openAllAboutBirds')}: ${displayName}`}
                            title={t('analytics.species.openAllAboutBirds')}
                          >
                            <ExternalLink class="size-4" />
                          </a>
                        {/if}
                        {#if hasSpeciesReferenceName(displayName)}
                          <a
                            href={getWikipediaUrl(displayName, getLocale(), species.common_name)}
                            target="_blank"
                            rel="noopener noreferrer"
                            class="btn btn-ghost btn-sm btn-square"
                            aria-label={`${t('analytics.species.openWikipedia')}: ${displayName}`}
                            title={t('analytics.species.openWikipedia')}
                          >
                            <span class="text-xs font-serif font-bold">W</span>
                          </a>
                        {/if}
                      </div>
                    </td>
                    <td class="font-semibold">{species.count}</td>
                    <td>
                      <div class="flex items-center gap-2">
                        <progress
                          class="progress w-20 {species.avg_confidence >= 0.8
                            ? 'progress-success'
                            : species.avg_confidence >= 0.4
                              ? 'progress-warning'
                              : 'progress-error'}"
                          value={species.avg_confidence}
                          max="1"
                        ></progress>
                        <span class="text-sm">{formatPercentage(species.avg_confidence)}</span>
                      </div>
                    </td>
                    <td>{formatPercentage(species.max_confidence)}</td>
                    <td class="text-sm">{formatDateTime(species.first_heard)}</td>
                    <td class="text-sm">{formatDateTime(species.last_heard)}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else}
          <!-- Narrow viewports: list cards -->
          <div class="space-y-2">
            {#each filteredSpecies as species (speciesKeys.get(species))}
              <SpeciesCardMobile {species} variant="list" onClick={handleSpeciesClick} />
            {/each}
          </div>
        {/if}
      {/if}

      <!-- Empty State -->
      {#if !isLoading && filteredSpecies.length === 0}
        <div class="text-center py-8 text-[var(--color-base-content)] opacity-50">
          <svg
            xmlns="http://www.w3.org/2000/svg"
            class="h-16 w-16 mx-auto mb-4 opacity-20"
            viewBox="0 0 20 20"
            fill="currentColor"
          >
            <path
              fill-rule="evenodd"
              d="M5 3a2 2 0 00-2 2v10a2 2 0 002 2h10a2 2 0 002-2V5a2 2 0 00-2-2H5zm9 4a1 1 0 10-2 0v6a1 1 0 102 0V7zm-3 2a1 1 0 10-2 0v4a1 1 0 102 0V9zm-3 3a1 1 0 10-2 0v1a1 1 0 102 0v-1z"
              clip-rule="evenodd"
            />
          </svg>
          <p>{t('analytics.species.noSpeciesFound')}</p>
        </div>
      {/if}
    </div>
  </div>
</div>

<!-- Mobile Species Detail Modal -->
<SpeciesDetailModal
  species={selectedSpecies}
  isOpen={showDetailModal}
  onClose={handleCloseDetailModal}
/>

<!-- Mobile Audio Player -->

<style>
  .card-padding {
    padding: 1rem;
  }

  @media (min-width: 768px) {
    .card-padding {
      padding: 1.5rem;
    }
  }

  /* Summary cards grid - matches grid-cols-1 md:grid-cols-2 lg:grid-cols-4 */
  .summary-cards-grid {
    display: grid;
    grid-template-columns: 1fr;
  }

  @media (min-width: 768px) {
    .summary-cards-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }

  @media (min-width: 1024px) {
    .summary-cards-grid {
      grid-template-columns: repeat(4, minmax(0, 1fr));
    }
  }

  .species-grid {
    display: grid;
    grid-template-columns: 1fr;
    gap: 1rem;
  }

  @media (min-width: 768px) {
    .species-grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }

  @media (min-width: 1024px) {
    .species-grid {
      grid-template-columns: repeat(3, minmax(0, 1fr));
    }
  }

  @media (min-width: 1280px) {
    .species-grid {
      grid-template-columns: repeat(4, minmax(0, 1fr));
    }
  }
</style>
