<script lang="ts">
  import { untrack } from 'svelte';
  import { t } from '../i18n';
  import { choiceValues, decodeLines, encodeLines } from './blockAnswer';

  let { role, label, value, answer, multi, onchange }: {
    role:string; label:string; value:string; answer:string; multi:boolean;
    onchange:(value:string, answer?:string)=>void;
  }=$props();
  function initialRows(){
    const answers=decodeLines(answer).split('\n');
    const options=value?decodeLines(value).split('\n'):['',''];
    return options.map((text,i)=>({text,correct:answers.includes(String(i))}));
  }
  let rows=$state(untrack(initialRows));
  function sync(){
    const next=choiceValues(rows);
    onchange(next.options,next.answer);
  }
  function move(i:number,delta:number){
    const item=rows.splice(i,1)[0]!;
    rows.splice(i+delta,0,item);sync();
  }
  const style='min-w-0 w-full rounded-md border border-border bg-background px-3 py-2 text-sm focus:ring-1 focus:ring-ring';
</script>
{#if role==='options'}
  <div class="space-y-2">
    <p class="text-xs text-muted-foreground">{$t('blocks.correct')}</p>
    {#each rows as row,i (row)}
      <div class="flex items-center gap-2">
        <input type={multi?'checkbox':'radio'} aria-label={$t('blocks.correct')+' '+(i+1)} checked={row.correct} onchange={(e)=>{
          if(!multi)rows.forEach(r=>r.correct=false);
          row.correct=e.currentTarget.checked;sync();
        }}/>
        <input class={style} aria-label={label+' '+(i+1)} value={row.text} oninput={e=>{row.text=e.currentTarget.value;sync()}}/>
        <button type="button" aria-label={$t('blocks.up')} disabled={!i} onclick={()=>move(i,-1)}>↑</button>
        <button type="button" aria-label={$t('blocks.down')} disabled={i===rows.length-1} onclick={()=>move(i,1)}>↓</button>
        <button type="button" aria-label={$t('blocks.remove')} disabled={rows.length<=2} onclick={()=>{rows.splice(i,1);sync()}}>×</button>
      </div>
    {/each}
    <button type="button" class="text-sm text-muted-foreground hover:text-foreground" onclick={()=>rows.push({text:'',correct:false})}>＋ {$t('blocks.option')}</button>
  </div>
{:else if role==='bool'}
  <select aria-label={label} class={style} {value} onchange={e=>onchange(e.currentTarget.value)}>
    <option value="">—</option><option value="true">{$t('blocks.yes')}</option><option value="false">{$t('blocks.no')}</option>
  </select>
{:else if ['items','accept'].includes(role)||value.includes('<br>')}
  <textarea class={style} rows="4" aria-label={label} placeholder={$t('blocks.lines')} value={decodeLines(value)} oninput={e=>onchange(encodeLines(e.currentTarget.value))}></textarea>
{:else}
  <input class={style} aria-label={label} inputmode={['value','tolerance_relative','tolerance_absolute'].includes(role)?'decimal':'text'} value={decodeLines(value)} oninput={e=>onchange(encodeLines(e.currentTarget.value))}/>
{/if}
